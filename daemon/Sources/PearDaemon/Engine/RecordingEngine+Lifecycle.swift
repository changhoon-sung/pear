import Foundation

extension RecordingEngine {
    /// Start recording with the given configuration.
    ///
    /// - Parameters:
    ///   - locale: Locale for speech recognition.
    ///   - device: Optional audio device identifier.
    ///   - systemAudio: Whether to also capture system audio.
    /// - Returns: The created session.
    @discardableResult
    public func start(
        locale: Locale = .current,
        device: String? = nil,
        systemAudio: Bool = false,
        model: RecognitionModel = .local
    ) async throws -> Session {
        lifecycleCommandsInFlight += 1
        defer { lifecycleCommandsInFlight -= 1 }

        // #109: an automatic recovery attempt can be suspended inside
        // `bringUpPipelines` right now. Let it finish first, so it cannot
        // resume after this start and leave a second pipeline running.
        // Loops and attempts only start in `.error`, so from any other
        // status this returns at once, unless an attempt that just
        // brought the engine up is still finishing.
        await cancelErrorRecoveryAndWait()

        guard status == .idle || status == .error || status == .unsupported else {
            throw RecordingEngineError.alreadyRecording
        }
        lifecycleGeneration += 1

        _ = try factory(for: model)
        recognitionModel = model

        // Reset backoff state on every entry into `.starting`. This is
        // a no-op when we came from `.idle` (a fresh `BackoffPolicy` is
        // already there), but it is load-bearing when we came from
        // `.error`: a prior surrender leaves `isExhausted == true`, and
        // the next transient failure would otherwise short-circuit
        // straight back to `recoveryExhausted` without retrying. See
        // PR #35 review (issue 2).
        resetRetryBudgets()
        // #42: a fresh `start()` always begins unparked. If the daemon
        // is being launched into a no-display environment, the next
        // bring-up will park itself.
        sysParkedAwaitingDisplay = false

        await setStatus(.starting)

        // Check permissions
        try await ensureMicrophonePermission()

        // #62 Layer A gate: confirm on-device transcription can run for this
        // locale (and download its model) before creating a session or bringing
        // up pipelines. On unsupported hardware/locale this sets `.unsupported`
        // and throws — degrading explicitly instead of crash-looping the
        // recognizer. Skipped after the first successful preparation.
        try await ensureTranscriptionAvailable(locale: locale)

        // Create session
        let session: Session
        do {
            session = try await repository.createSession(locale: locale)
        } catch {
            await setStatus(.error)
            await emit(.error("Failed to create session: \(error)", isTransient: false))
            throw error
        }

        let result = try await bringUpPipelines(
            session: session,
            locale: locale,
            device: device,
            systemAudio: systemAudio
        )
        // Persist last-known device + systemAudio so the next daemon-start
        // auto-start can restore the user's selection. Failure to save is
        // non-fatal — log via emit and continue.
        await persistLastKnownAudioConfig(device: device, systemAudio: systemAudio)
        return result
    }

    /// Sweep stranded `active` sessions to `interrupted`, then auto-start
    /// recording into a fresh active session. Used on daemon start
    /// to recover interrupted sessions while respecting an existing pause.
    ///
    /// Sequencing (load-bearing — see PR #33 review feedback):
    ///   1. Orphan sweep (no permission gate, no pause gate) — R9 says
    ///      stranded `active` rows from a prior crash MUST be closed on
    ///      every daemon start, regardless of subsequent gating decisions.
    ///   2. Pause-state restore check. The plan's U10 fail-safe
    ///      (privacy-critical): any DB read error or unrecognized state on
    ///      the pause columns → daemon stays in paused state, surfaces a
    ///      non-transient `pause_state_unverifiable` health warning, and
    ///      requires explicit user resume. The exact `pause_state_unverifiable`
    ///      token is matched on later by U9's TUI surface and U10's
    ///      health-warning machinery — do NOT change the wording.
    ///   3. Permission check. If denied → engine `.error`, throw.
    ///   4. Open a fresh active session and bring up pipelines.
    ///
    /// Failure modes:
    ///   - Sweep failure → engine `.error`, non-transient event, return nil
    ///     (no crash; future U6/U9 retry can pick this up, or the user can
    ///     resolve it manually via a future TUI command).
    ///   - Pause-column read failure → engine `.idle`, sweep already
    ///     committed, non-transient `pause_state_unverifiable` event,
    ///     return nil. Daemon stays paused — privacy invariant.
    ///   - Pause still active → engine `.idle`, non-transient event
    ///     explaining the skip, return nil.
    ///   - Permission denial → engine `.error`, throw `.permissionDenied`.
    ///   - Bringup failure (mic/system audio) → engine `.error`, throw
    ///     `.audioSourceFailed`. Sweep + fresh-session insert have
    ///     already committed.
    ///
    /// - Parameters:
    ///   - locale: Locale for speech recognition (default: `.current`).
    ///   - device: Optional audio device identifier (default: nil = system default).
    ///   - systemAudio: Whether to also capture system audio (default: true,
    ///                  matching the always-on recording goal).
    /// - Returns: The newly opened active session, or nil if the daemon
    ///   intentionally did not auto-start (pause restored, fail-safe
    ///   tripped, or sweep failed). Throws only on permission / bringup
    ///   failure where `.error` plus a thrown error is the right signal
    ///   to the caller (RunCommand).
    @discardableResult
    public func recoverOrphansAndAutoStart(
        locale: Locale = .current,
        device: String? = nil,
        systemAudio: Bool = true
    ) async throws -> Session? {
        guard status == .idle || status == .error else {
            throw RecordingEngineError.alreadyRecording
        }

        // Reset backoff state when coming out of `.error`. A prior
        // surrender leaves `isExhausted == true`; without this reset,
        // the next transient failure after the auto-start completes
        // would short-circuit back to `recoveryExhausted` instead of
        // honouring the curve. From `.idle` this is a no-op. See
        // PR #35 review (issue 2).
        resetRetryBudgets()
        // #42: a fresh daemon-start always begins unparked.
        sysParkedAwaitingDisplay = false

        // Step 1: orphan sweep first (independent of pause-state and
        // permissions). R9 — stranded `active` rows must be closed on
        // every daemon start. Failure here surfaces non-transiently and
        // ends the call without crashing or opening a fresh session.
        let sweptOrphanIds: [UUID]
        do {
            sweptOrphanIds = try await repository.sweepActiveOrphans()
        } catch {
            await setStatus(.error)
            await emit(.error(
                "Daemon-start: orphan sweep failed: \(error.localizedDescription)" +
                " — engine remains in error state, no fresh session opened." +
                " A future retry (U6/U9) or manual resolution will be needed.",
                isTransient: false
            ))
            return nil
        }

        // U12: prune swept orphans that meet any empty-criterion. The
        // repository check is conservative — orphans with real (post-dedup)
        // text or duration are KEPT (R9 says crashed sessions are valuable
        // even when interrupted). The pruner's behavior is identical to
        // the close-path call: dedup pass first, then maybeDeleteIfEmpty.
        for orphanId in sweptOrphanIds {
            await dedupAndMaybePrune(sessionId: orphanId)
        }

        // Step 2: privacy-critical pause-state restore check (ties to U10).
        // The U10 fail-safe is explicit: any DB read error or unrecognized
        // state on the pause columns → daemon stays in paused state,
        // surfaces a non-transient `pause_state_unverifiable` health
        // warning, requires explicit user resume. This closes the
        // privacy-violation path in plan-risk R-F where a corrupted /
        // unmigrated row could otherwise default to "resume into recording."
        switch await pauseAnchorState() {
        case .unverifiable(let error):
            // Fail-safe: stay paused (engine `.idle`). The orphan sweep has
            // already committed (step 1). Surface a non-transient warning
            // whose message contains the exact `pause_state_unverifiable`
            // token — U9's TUI surface and U10's health-warning machinery
            // match on this token.
            await emit(.error(
                "pause_state_unverifiable: failed to read pause columns on daemon start" +
                " (\(error.localizedDescription)). Daemon remains paused; explicit user" +
                " resume required.",
                isTransient: false
            ))
            return nil

        case .active(let mostRecent):
            await emit(.error("Daemon-start: pause is still active", isTransient: false))
            // Pre-populate locale + last-known device so a future
            // resume bringup uses the same configuration.
            currentLocale = mostRecent.locale
            lastUsedDevice = device
            lastUsedSystemAudio = systemAudio
            await enterPause(sessionId: mostRecent.id)
            return nil

        case .inactive:
            break
        }

        await setStatus(.starting)

        // Step 3: permission check. Failures here are user-resolvable
        // (TCC dialog) — engine ends in `.error` with a non-transient
        // event so the TUI can prompt the user.
        try await ensureMicrophonePermission()

        // Step 3b (#62): Layer A gate. Same as `start()` — confirm transcription
        // can run for this locale (and download its model) before opening a
        // session. On unsupported hardware this sets `.unsupported` and throws;
        // RunCommand's auto-start catch logs it and the daemon stays up.
        try await ensureTranscriptionAvailable(locale: locale)

        // Step 4: open a fresh active session. Sweep already ran in step 1.
        let session: Session
        do {
            session = try await repository.openFreshSession(locale: locale)
        } catch {
            await setStatus(.error)
            await emit(.error("Failed to open fresh session: \(error.localizedDescription)", isTransient: false))
            throw error
        }

        let result = try await bringUpPipelines(
            session: session,
            locale: locale,
            device: device,
            systemAudio: systemAudio
        )
        await persistLastKnownAudioConfig(device: device, systemAudio: systemAudio)
        return result
    }

    /// Stop recording and finalize the session.
    public func stop() async {
        _ = await stopCurrentSession(discarding: nil)
    }

    /// Only the session the caller confirmed can be stopped and removed.
    /// Drain audio and recognition first, then use the archive's transactional
    /// deletion so the feed, revisions, audio blocks and Finder mix go with it.
    func discard(session id: UUID) async throws {
        guard let archive, lifecycleCommandsInFlight == 0, !pauseInProgress, !isStopping else {
            throw ArchiveError.liveSessionChanged
        }
        if status == .paused {
            guard pausedSessionId == id else { throw ArchiveError.liveSessionChanged }
            pauseInProgress = true
            defer { pauseInProgress = false }
            try await archive.discardPaused(session: id)
            return
        }
        guard status == .recording, currentSession?.id == id,
              await stopCurrentSession(discarding: id) == id else {
            throw ArchiveError.liveSessionChanged
        }
        try await archive.delete(session: id)
    }

    private func stopCurrentSession(discarding target: UUID?) async -> UUID? {
        await waitForSwitch()
        lifecycleCommandsInFlight += 1
        defer { lifecycleCommandsInFlight -= 1 }

        // #109: wait out an in-flight recovery attempt before anything
        // else, so it cannot resume after this stop and claim
        // `.recording`. The generation bump follows the wait and the
        // guard: an attempt that failed while we waited has already put
        // its anchor back, and the teardown below closes that row
        // properly.
        await cancelErrorRecoveryAndWait()
        // The actor can be re-entered while waiting for recovery.
        if let target {
            guard status == .recording, currentSession?.id == target,
                  lifecycleCommandsInFlight == 1, !pauseInProgress else { return nil }
        }

        // Allow stopping from `.recovering` too (U5): an in-flight
        // restart must be cancellable mid-backoff so user-initiated
        // teardown is not blocked by the wait.
        //
        // And from `.error` (#109). With automatic recovery retrying from
        // `.error`, a stop that was a silent no-op there would be ignored
        // and the next attempt would start recording again. From `.error`
        // this runs the normal teardown: the anchor session row is closed,
        // dedup and prune run, and the engine lands in `.idle`.
        guard status == .recording
            || status == .starting
            || status == .recovering
            || status == .paused
            || status == .error else { return nil }
        lifecycleGeneration += 1

        if status == .paused {
            pausedSessionId = nil
            await setStatus(.idle)
            return nil
        }

        isStopping = true
        await setStatus(.stopping)

        // Cancel any in-flight restart tasks. Their `Task.sleep(for:)`
        // raises CancellationError and the loop returns early without
        // re-arming a rebuild attempt. Capture, cancel, then await to
        // guarantee the tasks have fully unwound before `stop()` returns —
        // otherwise their tail cleanup (which touches actor state) can
        // race against the test fixture's release of the engine, surfacing
        // as `freed pointer was not the last allocation` at process exit.
        let priorMicRestart = micRestartTask
        let priorSysRestart = sysRestartTask
        micRestartTask = nil
        sysRestartTask = nil
        priorMicRestart?.cancel()
        priorSysRestart?.cancel()
        await priorMicRestart?.value
        await priorSysRestart?.value

        await finishCapture()

        // Stop level throttling
        levelThrottleTask?.cancel()
        levelThrottleTask = nil

        // Stop diarization tick (#61). The DefaultDiarizationService and
        // SpeakerRegistry are kept on the engine — a future restart picks up
        // where we left off in the next bring-up.
        diarizationTickTask?.cancel()
        diarizationTickTask = nil

        // Drain capture before closing the row so tail finals keep their session.
        let closingSessionId = currentSession?.id
        if let id = closingSessionId {
            try? await repository.endSession(id)
        }
        currentSession = nil
        isSystemAudioEnabled = false

        // Clear U5 restart bookkeeping for the next start.
        resetRetryBudgets()
        // #42: clear parked-for-display flag — a fresh start() decides
        // its own parked state.
        sysParkedAwaitingDisplay = false

        resetShedReporting()

        micRecovery.clearGap()
        sysRecovery.clearGap()

        lastMicFormat = nil

        // U11: cancel any in-flight dedup-trigger debounce tasks. Their
        // sleeps will throw and the tasks return without invoking the
        // coordinator — a clean teardown.
        cancelPendingDedup()
        currentMicSegmentPeak = 0

        pendingDemarcate = false
        clearDemarcationRouting()

        // U12: dedup + empty-session prune for the just-closed session.
        // Done AFTER the cancel-all above so the synchronous pass we run
        // here is the only one in-flight. The pruner is no-op on
        // sessions that meet none of the empty criteria.
        if let id = closingSessionId, id != target {
            await dedupAndMaybePrune(sessionId: id)
        }

        await setStatus(.idle)
        isStopping = false
        return closingSessionId
    }

    /// The persisted pause anchor, which is the only durable record of
    /// user intent to stop capturing.
    ///
    /// U10 writes `pause_expires_at` / `paused_indefinitely` onto the
    /// session row, and that row outlives both the engine's in-memory
    /// pause markers and the daemon process itself. Engine status alone
    /// cannot stand in for it: `stop()` from `.paused`
    /// clears the in-memory markers and lands in `.idle`, deliberately
    /// leaving the row as-is, so a stopped-while-paused engine is
    /// indistinguishable from a plainly stopped one until you read the row.
    private enum PauseAnchorState {
        /// The user is paused and capture must not resume on its own.
        case active(Session)
        /// No persisted pause.
        case inactive
        /// The anchor could not be read, so we cannot prove the user is
        /// not paused. Callers must treat this as "stay stopped."
        case unverifiable(Error)
    }

    private func pauseAnchorState() async -> PauseAnchorState {
        let mostRecent: Session?
        do {
            mostRecent = try await repository.mostRecentlyModifiedSession()
        } catch {
            return .unverifiable(error)
        }
        guard let mostRecent else { return .inactive }
        // Treat even an expired legacy timer as paused until explicitly resumed.
        let stillActive = mostRecent.pausedIndefinitely || mostRecent.pauseExpiresAt != nil
        return stillActive ? .active(mostRecent) : .inactive
    }

    // MARK: - Cleanup

    func cleanup() async {
        micRestartTask?.cancel()
        micRestartTask = nil
        sysRestartTask?.cancel()
        sysRestartTask = nil
        await tearDownCapturePipelines()
        diarizationTickTask?.cancel()
        diarizationTickTask = nil
        currentSession = nil
        resetRetryBudgets()
        // #42: cleanup is also called from `pause()` and other teardown
        // paths; always clear the parked flag so the next bring-up
        // decides afresh.
        sysParkedAwaitingDisplay = false
        micRecovery.clearGap()
        sysRecovery.clearGap()

        gapStartedAt = nil
        lastMicFormat = nil
        cancelPendingDedup()
        currentMicSegmentPeak = 0
        pausedSessionId = nil
        pendingDemarcate = false
        clearDemarcationRouting()
    }
}
