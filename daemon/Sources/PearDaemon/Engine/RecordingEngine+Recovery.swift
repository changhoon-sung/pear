import Foundation

extension RecordingEngine {
    /// Rebuild both pipelines around `session` after a gap in capture,
    /// letting the U6 heal rule choose between reusing the session and
    /// rolling it over. Shared by the wake path and #109's recovery
    /// attempts, so both make the same decisions and emit the same events.
    ///
    /// - Parameters:
    ///   - session: the session to rebuild around (the recovery anchor).
    ///   - gap: seconds without capture, fed to the heal rule.
    ///   - reasonPrefix: prefix of the `.recovering(reason:)` event,
    ///     `"<prefix>:gap=<N>s"`. `"wake"` reproduces the wake reason.
    ///   - failureLabel: leads the failure messages. `"Wake"` reproduces
    ///     the wake path's strings.
    /// - Returns: the session this rebuild targeted: the original on
    ///   reuse, the fresh one on rollover, or the original if the fresh
    ///   session could not be opened.
    @discardableResult
    func rebuildAfterGap(
        session: Session,
        gap: TimeInterval,
        reasonPrefix: String,
        failureLabel: String
    ) async -> Session {
        gapRebuildInFlight = true
        defer { gapRebuildInFlight = false }
        let entryGeneration = lifecycleGeneration
        var target = session

        // A gap rebuild is a full rebuild, so it gets a full retry budget,
        // for the same reason `start()` and `resume()` reset here: a prior
        // surrender leaves `isExhausted == true`, and the first
        // post-rebuild hiccup would short-circuit straight back to
        // `recoveryExhausted` against a budget spent before the gap.
        resetRetryBudgets()

        let currentDeviceUID = captureDeviceUID(observed: deviceUIDProvider())
        let outcome = HealRule.decide(
            gap: gap,
            deviceUID: currentDeviceUID,
            lastDeviceUID: lastDeviceUID,
            thresholdSeconds: healThresholdSeconds
        )

        await emit(.recovering(reason: "\(reasonPrefix):gap=\(Int(gap.rounded()))s"))

        switch outcome {
        case .reuseSession(let healMarker):
            // Stage the heal marker for the first segment of each
            // rebuilt pipeline so the post-gap transcription carries
            // the U2-schema `heal_marker` annotation.
            micRecovery.stage(marker: healMarker, gap: gap)
            sysRecovery.stage(marker: healMarker, gap: gap)

            do {
                _ = try await bringUpPipelines(
                    session: session,
                    locale: currentLocale,
                    device: currentDevice,
                    systemAudio: isSystemAudioEnabled
                )
            } catch {
                // bringUpPipelines transitions to .error on failure and
                // emits a non-transient error event.
                await emit(.error(
                    "\(failureLabel) (reuse) bring-up failed: \(error.localizedDescription)",
                    isTransient: false
                ))
            }

        case .rollover:
            // Close current session as `interrupted`. Use the same
            // path orphan-sweep uses (sweepActiveOrphans then
            // openFreshSession) since the active session is effectively
            // an "orphan" of the pre-gap capture.
            do {
                let sweptIds = try await repository.sweepActiveOrphans()
                let fresh = try await repository.openFreshSession(locale: currentLocale)
                target = fresh
                // U12: prune the just-closed session(s) if empty. Done
                // AFTER opening the fresh session so the new session is
                // already in place when the prune commits. The new
                // session is `active` and therefore not eligible for the
                // pruner's defensive guard.
                for sweptId in sweptIds {
                    await dedupAndMaybePrune(sessionId: sweptId)
                }
                _ = try await bringUpPipelines(
                    session: fresh,
                    locale: currentLocale,
                    device: currentDevice,
                    systemAudio: isSystemAudioEnabled
                )
                // Emit a healed event reflecting the gap that triggered
                // the rollover so the TUI surfaces a visible recovery.
                await emit(.healed(gapSeconds: gap))
            } catch {
                await emit(.error(
                    "\(failureLabel) (rollover) failed: \(error.localizedDescription)",
                    isTransient: false
                ))
                await setStatus(.error)
            }
        }

        // #109: keep the recovery anchor through a failed bring-up.
        // `bringUpPipelines`' mic-failure path runs `cleanup()`, which
        // drops `currentSession`, so without this one failed attempt would
        // end every later retry. The row is still `active` in the
        // repository, and the surrender contract (see `currentSession`)
        // is that `.error` keeps its session. Skipped when a lifecycle
        // command ran meanwhile: a `stop()` or `pause()` that landed
        // during a wake rebuild closed the session on purpose, and
        // bringing it back would let the timer record again. Also skipped
        // with recovery switched off, so interval 0 keeps a failed wake's
        // earlier behavior (no session) exactly.
        if errorRecoveryInterval > .zero
            && status == .error
            && currentSession == nil
            && lifecycleGeneration == entryGeneration {
            currentSession = target
        }
        return target
    }

    // MARK: - Automatic recovery from `.error`

    /// What asked for a recovery attempt. Only the timer is gated on the
    /// cause of the surrender; both share the rate limit.
    enum ErrorRecoveryTrigger: String {
        case timer
        case deviceChange = "device-change"
    }

    /// Start the recovery timer if it should be running and is not. Sync
    /// so it can run from a `defer`.
    func armErrorRecoveryLoopIfNeeded() {
        guard errorRecoveryInterval > .zero,
              errorRecoveryTask == nil,
              status == .error else { return }
        errorRecoveryTask = Task { [weak self] in
            await self?.runErrorRecoveryLoop()
        }
    }

    /// Sleep one interval, attempt, repeat, until cancelled. Cancellation
    /// arrives from `setStatus` when the engine leaves `.error`, or from
    /// `cancelErrorRecoveryAndWait()`.
    private func runErrorRecoveryLoop() async {
        repeat {
            do {
                try await errorRecoverySleep(errorRecoveryInterval)
            } catch {
                return
            }
            if Task.isCancelled { return }
            await attemptErrorRecovery(trigger: .timer)
        } while !Task.isCancelled
    }

    /// Cancel the recovery loop and any in-flight attempt, and wait for
    /// both to unwind. Once this returns, the caller's own teardown cleans
    /// up whatever the attempt built, and the attempt can no longer
    /// overtake it.
    ///
    /// Each task stays in its slot while this waits, and a slot is cleared
    /// only after its task has finished (and only if it still holds that
    /// task). So a second command that arrives meanwhile (socket commands
    /// run concurrently) finds the same tasks and waits for the same
    /// attempt, instead of finding empty slots, acting at once, and being
    /// overtaken by the attempt's bring-up tail.
    ///
    /// Repeats while either slot is non-nil. It terminates: while the old
    /// loop still holds its slot, a failed attempt cannot arm another
    /// loop, and a loop armed after a success followed by a new surrender
    /// only sleeps, because the caller holds `lifecycleCommandsInFlight`
    /// and no attempt can start. Must never be reached from inside an
    /// attempt, or it would wait on its own task.
    func cancelErrorRecoveryAndWait() async {
        while errorRecoveryTask != nil || errorRecoveryAttemptTask != nil {
            let loop = errorRecoveryTask
            let attempt = errorRecoveryAttemptTask
            loop?.cancel()
            attempt?.cancel()
            await loop?.value
            await attempt?.value
            if errorRecoveryTask == loop { errorRecoveryTask = nil }
            if errorRecoveryAttemptTask == attempt { errorRecoveryAttemptTask = nil }
        }
    }

    private var errorRecoveryIntervalSeconds: TimeInterval {
        let comps = errorRecoveryInterval.components
        return TimeInterval(comps.seconds) + TimeInterval(comps.attoseconds) / 1e18
    }

    /// Whether a recovery attempt may run right now, excluding the mic
    /// preflight. Read before and again after the preflight's `await`,
    /// since the actor can be re-entered across it.
    private func errorRecoveryAllowed(trigger: ErrorRecoveryTrigger) -> Bool {
        guard errorRecoveryInterval > .zero,
              lifecycleCommandsInFlight == 0,
              status == .error,
              !isStopping,
              gapStartedAt == nil,
              errorRecoveryAttemptTask == nil,
              !gapRebuildInFlight,
              micRestartTask == nil,
              sysRestartTask == nil else { return false }
        // No anchor means the error came from a failure before any session
        // existed, and an explicit `start` is required. Daemon start can
        // reach `.error` (orphan-sweep failure) BEFORE its privacy-critical
        // pause-state check, so opening a session here could record
        // through a persisted pause (plan risk R-F).
        guard currentSession != nil else { return false }
        if trigger == .timer && lastSurrenderWasPermission { return false }
        // One attempt per interval, whichever trigger fires. This is what
        // keeps headset renegotiation churn (#118) to one rebuild.
        if let last = lastErrorRecoveryAttemptAt,
           nowProvider().timeIntervalSince(last) < errorRecoveryIntervalSeconds {
            return false
        }
        return true
    }

    /// One bounded attempt to leave `.error` with a full rebuild around
    /// the surviving session, through the same helper as wake. U5's
    /// restart path cannot do this: `beginRecovering` does not leave
    /// `.error` and `maybeRestoreRecordingStatus` refuses to act in it.
    ///
    /// Silent when it declines: it is asked every interval, so the early
    /// returns log nothing. The only events are the helper's.
    func attemptErrorRecovery(trigger: ErrorRecoveryTrigger) async {
        guard errorRecoveryAllowed(trigger: trigger),
              let anchor = currentSession else { return }

        // A revoked microphone grant can surface at bring-up as a generic
        // audio-source failure, so the cause flag alone does not catch it.
        // `checkPermissions()` reads the recorded answer and never prompts.
        let permissions = await permissionService.checkPermissions()
        guard permissions.microphoneGranted, !Task.isCancelled else { return }

        guard errorRecoveryAllowed(trigger: trigger),
              currentSession?.id == anchor.id else { return }

        lastErrorRecoveryAttemptAt = nowProvider()
        let task: Task<Void, Never> = Task { [weak self] in
            await self?.runErrorRecoveryAttempt(anchor: anchor, trigger: trigger)
        }
        errorRecoveryAttemptTask = task
        await task.value
        if errorRecoveryAttemptTask == task {
            errorRecoveryAttemptTask = nil
        }
    }

    private func runErrorRecoveryAttempt(anchor: Session, trigger: ErrorRecoveryTrigger) async {
        // Clear whatever pipeline survived the surrender (for example the
        // system pipeline after a mic-side surrender) so the rebuild does
        // not leave two running.
        await tearDownCapturePipelines()
        // A lifecycle command that cancelled this attempt during the
        // teardown is waiting for it and owns what happens next. Opening
        // the mic now would only hand that command a pipeline to undo.
        guard !Task.isCancelled else { return }

        let now = nowProvider()
        let gap = now.timeIntervalSince(errorEnteredAt ?? now)
        await rebuildAfterGap(
            session: anchor,
            gap: gap,
            reasonPrefix: "error-recovery:\(trigger.rawValue)",
            failureLabel: "Error recovery"
        )
    }
}
