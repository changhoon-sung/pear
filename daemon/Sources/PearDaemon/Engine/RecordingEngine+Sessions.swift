import Foundation

/// The session that owns speech captured before this manual split.
struct SessionBoundary {
    let previousSession: UUID
    let time: Date
    let minimumDuration: TimeInterval
}

extension RecordingEngine {
    // MARK: - Pause / Resume / Demarcate

    /// Hard pause. Closes the current session cleanly, tears down both
    /// pipelines, releases the power assertion, and persists pause state
    /// on the most-recent session row so daemon restart re-enters the
    /// paused state (R-F privacy invariant).
    ///
    /// While paused: NO audio capture, NO recognizer, NO power assertion.
    public func pause() async throws {
        await waitForSwitch()
        lifecycleCommandsInFlight += 1
        defer { lifecycleCommandsInFlight -= 1 }

        // Allowed-from gate. From `.recording`, `.recovering`, or `.error`:
        // valid pause entry (R3 — pause is always available, even from a
        // surrendered engine). From `.paused`/`.starting`/`.stopping`/
        // `.idle`: reject — there's nothing to pause cleanly.
        guard status == .recording || status == .recovering || status == .error else {
            throw RecordingEngineError.notRecording
        }
        if pauseInProgress { throw RecordingEngineError.notRecording }
        pauseInProgress = true
        defer { pauseInProgress = false }

        // #109: wait out an in-flight recovery attempt so it cannot
        // resume after the pause and start capturing (privacy). The wait
        // can change the status (the attempt may have reached
        // `.recording`, or failed back into `.error`), so the gate is
        // checked again afterwards.
        await cancelErrorRecoveryAndWait()
        guard status == .recording || status == .recovering || status == .error else {
            throw RecordingEngineError.notRecording
        }
        lifecycleGeneration += 1

        // Cancel queued splits but keep routing until both recognizers drain.
        pendingDemarcate = false

        // Cancel any in-flight backoff/restart tasks. Their cancellable
        // sleeps abort with CancellationError and the tasks return early.
        micRestartTask?.cancel()
        micRestartTask = nil
        sysRestartTask?.cancel()
        sysRestartTask = nil

        await finishCapture()

        levelThrottleTask?.cancel()
        levelThrottleTask = nil

        // Release the power assertion now that no capture is in flight.
        // The `.recording → .paused` transition in `setStatus` would
        // also release it, but releasing here is idempotent and makes
        // the ordering explicit.
        powerAssertion.release()

        // Close the current session (if any) and run dedup + prune
        // exactly like the `stop()` close-path. The closing session
        // becomes our pause anchor.
        let closingSessionId = currentSession?.id
        if let id = closingSessionId {
            try? await repository.endSession(id)
        }
        currentSession = nil
        cancelPendingDedup()

        // Persist pause state on the just-closed session (the canonical
        // anchor — `mostRecentlyModifiedSession()` will return this row
        // on daemon-start).
        if let id = closingSessionId {
            do {
                try await repository.setPauseState(sessionId: id)
            } catch {
                // Persistence failed. Surface non-transient — the user's
                // pause intent could not be persisted, so a daemon restart
                // would silently resume into recording. Rather than
                // silently degrade, we still enter `.paused` in-memory but
                // emit a non-transient warning matching U4's
                // `pause_state_unverifiable` token so the TUI surfaces it.
                await emit(.error(
                    "pause_state_unverifiable: failed to persist pause state on session \(id) (\(error.localizedDescription))",
                    isTransient: false
                ))
            }
        }

        // Now run dedup + prune for the just-closed session (synchronous).
        if let id = closingSessionId {
            await dedupAndMaybePrune(sessionId: id)
        }

        // In-memory pause state.
        await enterPause(sessionId: closingSessionId)
    }

    func enterPause(sessionId: UUID?) async {
        pausedSessionId = sessionId
        await setStatus(.paused)
        await emit(.pauseStateChanged(paused: true))
    }

    /// Explicitly clear the pause and start a fresh recording.
    public func resume() async throws {
        lifecycleCommandsInFlight += 1
        defer { lifecycleCommandsInFlight -= 1 }
        guard status == .paused else {
            throw RecordingEngineError.notRecording
        }
        if pauseInProgress { throw RecordingEngineError.notRecording }
        lifecycleGeneration += 1
        pauseInProgress = true
        defer { pauseInProgress = false }

        // Clear pause state on the anchor session row.
        if let anchorId = pausedSessionId {
            do {
                try await repository.clearPauseState(sessionId: anchorId)
                onSessionClosed(anchorId, false)
            } catch {
                // Best-effort — log transient. A failure here doesn't
                // prevent the resume; the columns may simply re-trigger
                // the pause-state-restore guard on the next daemon start
                // (depending on the row's actual state).
                await emit(.error(
                    "Failed to clear pause state on session \(anchorId): \(error.localizedDescription)",
                    isTransient: true
                ))
            }
        }

        // Reset U5 backoff state — we're entering a fresh recording session.
        resetRetryBudgets()

        await setStatus(.starting)

        // Open a fresh active session. Permissions are NOT re-checked on
        // resume — the user's prior consent is still in force; if a TCC
        // revocation lands, U8's revocation-detector surfaces it on the
        // first failed bring-up.
        let session: Session
        do {
            session = try await repository.openFreshSession(locale: currentLocale)
        } catch {
            await setStatus(.error)
            await emit(.error(
                "Resume: failed to open fresh session: \(error.localizedDescription)",
                isTransient: false
            ))
            // Clear pause state in-memory so subsequent commands don't
            // think we're still paused.
            pausedSessionId = nil
            await emit(.pauseStateChanged(paused: false))
            throw error
        }

        // Bring up pipelines around the fresh session, restoring the
        // pre-pause device + system-audio configuration.
        do {
            _ = try await bringUpPipelines(
                session: session,
                locale: currentLocale,
                device: lastUsedDevice,
                systemAudio: lastUsedSystemAudio
            )
        } catch {
            // bringUpPipelines already transitioned to `.error` and
            // emitted a non-transient event. Clear pause-state markers.
            pausedSessionId = nil
            await emit(.pauseStateChanged(paused: false))
            throw error
        }

        // Pause-state cleanup.
        pausedSessionId = nil

        await emit(.pauseStateChanged(paused: false))
    }

    /// Atomic session boundary at T = `nowProvider()`. Closes the current
    /// session at T (sets `endedAt`), opens a fresh active session at T,
    /// and seeds timestamp-based segment routing so in-flight partial
    /// transcriptions land on the correct side of the boundary.
    ///
    /// Pipelines continue uninterrupted — no audio teardown, no recognizer
    /// reset.
    ///
    /// - Returns: the newly opened active session.
    @discardableResult
    public func demarcate() async throws -> Session {
        await waitForSwitch()
        switch status {
        case .recording:
            return try await performDemarcate()
        case .recovering:
            // Queue: the next return-to-`.recording` transition applies
            // the boundary. Better UX than reject — a Shift+N press during
            // a transient blip splits the session as the user expects.
            pendingDemarcate = true
            // Caller still wants a Session value back; the contract here
            // is "the boundary will fire when recovery completes." We
            // return the current session (effectively the closing one)
            // so the caller has a non-nil result. `performDemarcate` is
            // private — tests exercise the queued path by entering
            // `.recovering` via the public surface (e.g. driving a
            // recovery scenario) rather than poking the private method.
            if let current = currentSession { return current }
            throw RecordingEngineError.notRecording
        case .paused:
            // Reject — paused has no current session to demarcate. The
            // user must explicitly resume first ("press p to resume").
            throw RecordingEngineError.notRecording
        case .idle, .starting, .stopping, .error, .unsupported:
            throw RecordingEngineError.notRecording
        }
    }

    /// The actual demarcate implementation, factored so the queued path
    /// (`pendingDemarcate` -> heal completion) can call it on the same
    /// terms.
    func performDemarcate() async throws -> Session {
        lifecycleCommandsInFlight += 1
        defer { lifecycleCommandsInFlight -= 1 }
        guard !pauseInProgress, !isStopping, splitWaiters == nil,
              let closing = currentSession else {
            throw RecordingEngineError.notRecording
        }

        // Results arriving during the transaction must see either the committed
        // split or the original session after rollback. Never wait for an input
        // to drain while holding this gate.
        splitWaiters = []
        defer {
            let waiters = splitWaiters
            splitWaiters = nil
            for waiter in waiters ?? [] { waiter.resume() }
        }
        let demarcateAt = nowProvider()

        // Close the current session at T AND open a fresh active session
        // in a single atomic write. The cluster-4 review caught a bug
        // where this path used `try?` on `endSession` followed by a
        // separate `openFreshSession`: a UPDATE failure (e.g. disk
        // pressure, lock contention surfaced as throw) was swallowed
        // while the INSERT still ran, leaving the DB with two
        // `status='active'` rows — a hard invariant break.
        //
        // `closeAndOpenSession` runs both statements inside one GRDB
        // write transaction; either both commit or neither does, and
        // any error propagates to `demarcate()`'s caller.
        let fresh = try await repository.closeAndOpenSession(
            closingId: closing.id,
            locale: currentLocale
        )

        let hasFinals = segmentCount > 0
        // Cleanup runs after the inputs drain. Freeze the policy at the split
        // so a later change cannot delete a recording already in the archive.
        sessionBoundaries.append(SessionBoundary(previousSession: closing.id, time: demarcateAt,
                                                 minimumDuration: emptySessionMinDurationSeconds))
        segmentCount = 0

        // Cancel any pending heal-marker — a demarcate is a clean session
        // boundary, NOT a heal-in-place. The first segment of the new
        // session does NOT carry a heal marker.
        micRecovery.clearGap()
        sysRecovery.clearGap()

        // Replace currentSession AFTER seeding routing so a concurrent
        // segment-finalize sees consistent state.
        currentSession = fresh

        // A title can be prepared now. Never delete an apparently empty
        // session while either recognizer may still deliver its first final.
        if hasFinals { onSessionClosed(closing.id, true) }
        return fresh
    }

    func waitForSplit() async {
        while splitWaiters != nil {
            await withCheckedContinuation { splitWaiters?.append($0) }
        }
    }

    func sessionForAudio(at capturedAt: Date) async -> UUID? {
        await waitForSplit()
        guard let session = currentSession else { return nil }
        return routedSession(for: capturedAt, current: session.id)
    }

    /// A newer mic final proves nothing about older system audio (or vice
    /// versa). Keep every boundary until this capture drains, even in silence.
    func routedSession(for capturedAt: Date, current: UUID) -> UUID {
        guard let last = sessionBoundaries.last, capturedAt < last.time else { return current }
        return sessionBoundaries.first { capturedAt < $0.time }?.previousSession ?? current
    }

    func finishSplitSessions() async {
        let completed = sessionBoundaries
        sessionBoundaries.removeAll()
        for boundary in completed {
            await dedupAndMaybePrune(sessionId: boundary.previousSession, minimumDuration: boundary.minimumDuration)
        }
    }

    /// Test-only read of `pendingDemarcate`. Used by cluster-4 tests to
    /// verify the pause()-clears-queued-demarcate invariant. Production
    /// callers must not observe this state directly — its lifecycle is
    /// owned by `demarcate` / `pause` / `maybeRestoreRecordingStatus`.
    internal var pendingDemarcateForTesting: Bool {
        return pendingDemarcate
    }
}
