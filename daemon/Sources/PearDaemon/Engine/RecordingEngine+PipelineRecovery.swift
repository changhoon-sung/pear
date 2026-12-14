import AVFoundation
import Foundation

/// The two inputs have independent retry budgets and gap markers. A marker
/// is consumed when constructing a segment. A healed event waits for a commit.
struct SourceRecovery {
    var backoff = BackoffPolicy()
    private var marker: String?
    private(set) var healedGap: TimeInterval?

    mutating func restarted(after gap: TimeInterval) {
        let seconds = max(0, Int(gap.rounded()))
        stage(marker: "after_gap:\(seconds)s", gap: gap)
        backoff.recordRestart()
    }

    mutating func stage(marker: String, gap: TimeInterval) {
        self.marker = marker
        healedGap = gap
    }

    mutating func markShed(_ marker: String) {
        self.marker = marker
    }

    mutating func takeMarker() -> String? {
        defer { marker = nil }
        return marker
    }

    mutating func clearGap() {
        marker = nil
        healedGap = nil
    }

    mutating func finalized() {
        backoff.recordSegmentFinalized()
        backoff.tryReset()
    }

    mutating func didReportGap() {
        healedGap = nil
    }
}

extension RecordingEngine {
    /// Rebuilding both inputs starts a fresh budget. A pending gap may
    /// still belong to the next final in a reused session.
    func resetRetryBudgets() {
        micRecovery.backoff = BackoffPolicy()
        sysRecovery.backoff = BackoffPolicy()
    }

    /// Recognizer-error entry point. Dispatches to the per-source
    /// `restart…Pipeline(reason:)` so U5's bounded-backoff machinery can
    /// rebuild without surfacing the failure to the user as long as the
    /// policy stays under the surrender threshold.
    ///
    /// Cancellation errors arriving from a teardown (e.g. an in-flight
    /// `restartMicPipeline` finishing the previous handle's stream) are
    /// silently ignored — only genuine recognizer failures should
    /// trigger a fresh restart attempt.
    func handleRecognizerError(_ error: Error, source: AudioSourceType) async {
        if switchingSources.contains(source) { return }
        let message = error.localizedDescription
        let isCancellation = (error is CancellationError)
            || message.lowercased().contains("cancel")
        if isCancellation { return }

        // If we're already in the middle of stopping, don't spawn a
        // restart — the user-initiated teardown owns the state machine.
        if isStopping || (pauseInProgress && status == .recording) || status == .stopping || status == .idle { return }

        // U8: mic-side TCC revocation surface. AVAudioEngine permission
        // errors (typically `kAudioServicesNoSuchHardware`-class or
        // AVAudioSession permission-denied errors) are NON-RETRYABLE —
        // cycling through U5's backoff loop on TCC revocation produces
        // ambiguous orange-indicator flicker while silently failing.
        // The exact `MIC_OR_SCREEN_PERMISSION_REVOKED` token is
        // load-bearing: U9's TUI surface matches on it.
        if source == .microphone,
           MicrophonePermissionErrorDetector.isPermissionRevocation(error) {
            await handleMicrophonePermissionRevoked(message: message)
            return
        }

        switch source {
        case .microphone:
            // Drop duplicate failures while a restart is already running.
            if micRestartTask != nil { return }
            await scheduleMicRestart(reason: "recognizer:\(message)", errorCode: errorCode(for: error))
        case .systemAudio:
            if sysRestartTask != nil { return }
            await scheduleSysRestart(reason: "recognizer:\(message)", errorCode: errorCode(for: error))
        }
    }

    /// Handle a microphone TCC-revocation surface. Tear down the mic
    /// pipeline (no rebuild), emit the load-bearing
    /// `MIC_OR_SCREEN_PERMISSION_REVOKED` `recoveryExhausted` event,
    /// transition to `.error`. Mirrors the SCStream `userDeclined`
    /// path (see `systemAudioPermissionRevoked()` below) so the TUI
    /// surfaces a single non-transient failure regardless of which
    /// pipeline tripped the revocation.
    private func handleMicrophonePermissionRevoked(message: String) async {
        // Cancel any in-flight mic restart loop — it would only
        // re-enter this path on the next attempt anyway.
        micRestartTask?.cancel()
        micRestartTask = nil

        // Tear down the mic pipeline so the engine is in a clean
        // state when the user re-grants permission and a future
        // command (or U6/U9 retry path) re-attempts bringup.
        recognizerTask?.cancel()
        recognizerTask = nil
        await micRecognizerHandle?.stop()
        micRecognizerHandle = nil
        await micStopClosure?()
        await drainCapture(.microphone)
        micStopClosure = nil

        await emit(.recoveryExhausted(reason: micOrScreenPermissionRevokedToken))
        await setStatus(.error)
        lastSurrenderWasPermission = true
    }

    /// Compute a stable error code for backoff "same-error" tracking.
    /// Strategy: if the error is an `NSError`, use `domain#code`; otherwise,
    /// use the type name. This gives U5's `BackoffPolicy` a deterministic
    /// key string without coupling to any specific error enum.
    nonisolated func errorCode(for error: Error) -> String {
        // Delegates so there is exactly one key function. The bare
        // `error as NSError` this used to do collapsed every
        // `SystemAudioError.captureFailed` onto a single key (the
        // mangled enum type name, code 0), which had two effects on
        // `BackoffPolicy`: distinct SCStream codes became
        // indistinguishable, and the same physical fault counted in one
        // bucket arriving from bring-up and another arriving from the
        // delegate — so "same error five times" needed ten. Errors that
        // are not wrapped pass through with identical `domain#code`
        // behaviour, so the mic path is unaffected.
        SystemAudioErrorClassifier.backoffKey(for: error)
    }

    // MARK: - Restart machinery

    /// Schedule a mic-pipeline restart and remember the in-flight task
    /// so concurrent error reports / `stop()` can join or cancel it.
    func scheduleMicRestart(reason: String, errorCode: String) async {
        let task: Task<Void, Never> = Task { [weak self] in
            guard let self else { return }
            await self.restartMicPipeline(reason: reason, errorCode: errorCode)
        }
        micRestartTask = task
    }

    func scheduleSysRestart(reason: String, errorCode: String) async {
        let task: Task<Void, Never> = Task { [weak self] in
            guard let self else { return }
            await self.restartSystemPipeline(reason: reason, errorCode: errorCode)
        }
        sysRestartTask = task
    }

    /// Restart the microphone pipeline with bounded exponential backoff (U5).
    ///
    /// Sequence:
    ///   1. Set status to `.recovering`, broadcast `.recovering(reason:)`.
    ///   2. Tear down the current mic pipeline (recognizer task, recognizer
    ///      handle, audio source).
    ///   3. Record the error in `micRecovery.backoff`. If the policy surrenders,
    ///      broadcast `.recoveryExhausted(reason:)`, set status to
    ///      `.error`, exit. The engine will only recover via external
    ///      stimulus (resume, device-change — see plan's "Engine-state
    ///      recovery from `error`" section).
    ///   4. Sleep for the backoff delay. The sleep is cancellable —
    ///      `stop()` cancels the restart task and the wait aborts cleanly.
    ///   5. Rebuild the mic pipeline (audio source + recognizer +
    ///      consumer task). The recognizer is created via the same
    ///      `speechRecognizerFactory` used at start time; the
    ///      SpeechAnalyzer factory implementation owns the `@MainActor`
    ///      hop internally per project convention.
    ///   6. On success: stage `pendingMicHealMarker` for the first
    ///      finalized segment, pre-compute `pendingMicHealedGap`, restore
    ///      status to `.recording` (unless sys is also recovering).
    ///
    /// **Heal-rule scope (U5):** always reuses the current session and
    /// stamps `heal_marker = "after_gap:<N>s"` on the next segment.
    /// Session rollover for long gaps is U6's heal-rule decision, not U5's.
    func restartMicPipeline(reason: String, errorCode: String) async {
        await beginRecovering(reason: reason)
        let entryTime = Date()

        // Tear down the current mic pipeline. Cancellation of the
        // existing recognizerTask is the load-bearing step — it stops
        // the consumer that would otherwise re-emit the same error and
        // re-enter this method.
        recognizerTask?.cancel()
        recognizerTask = nil
        await micRecognizerHandle?.stop()
        micRecognizerHandle = nil
        await micStopClosure?()
        await drainCapture(.microphone)
        micStopClosure = nil

        // Record the error and decide whether to wait or surrender.
        let outcome = micRecovery.backoff.record(error: errorCode)
        switch outcome {
        case .exhausted:
            await emit(.recoveryExhausted(reason: reason))
            await setStatus(.error)
            micRestartTask = nil
            return
        case .delay(let duration):
            // Cancellable sleep — `stop()` triggers Task cancellation
            // which makes this throw and return cleanly.
            do {
                try await backoffSleep(duration)
            } catch {
                // Either cancelled by `stop()` or by another teardown.
                micRestartTask = nil
                return
            }
        }

        // If `stop()` arrived during the wait, do NOT rebuild.
        if isStopping || status == .stopping || status == .idle || Task.isCancelled {
            micRestartTask = nil
            return
        }

        // Rebuild.
        do {
            let (buffers, format, stopMic) = try await audioSourceFactory.makeMicrophoneSource(device: currentDevice)
            micStopClosure = stopMic
            // #104: a fresh pipeline gets a fresh silence window.
            micSilenceWatchdog.reset()
            // U7: refresh cached mic format on successful rebuild so
            // a subsequent device-change handler compares against the
            // post-restart format, not the pre-restart format.
            lastMicFormat = format
            // Refresh the cached device UID — a config-change-driven
            // restart may have landed on a new default-input device.
            lastDeviceUID = captureDeviceUID(observed: deviceUIDProvider())

            let micBuffers = tappedStream(buffers, format: format, isMic: true)
            let recognizer = try await speechRecognizerFactory.makeRecognizer(
                locale: currentLocale,
                format: format,
                source: .microphone,
                fastResults: lowLatencyTranscription
            )
            attach(recognizer, to: .microphone, buffers: micBuffers)

            micRecovery.restarted(after: Date().timeIntervalSince(entryTime))
        } catch {
            // Rebuild itself failed (e.g. `makeMicrophoneSource` or
            // `makeRecognizer` threw immediately). Without explicit
            // re-scheduling here, `handleRecognizerError` never fires
            // again — there is no recognizer consumer task left to
            // surface a failure — so the mic pipeline would stay stuck
            // until the next external stimulus (device-change,
            // sleep/wake). The original `record(error:)` call near the
            // top of this function already bumped the policy for this
            // attempt; the rebuild failure is the realization of that
            // same attempt. We re-enter the restart loop by enqueuing
            // a fresh task, which calls `record(error:)` again at its
            // top — counting as the next attempt. See PR #35 review
            // (issues 3 & 4).
            await emit(.error(
                "Mic pipeline rebuild failed: \(error.localizedDescription)",
                isTransient: true
            ))
            let nestedCode = self.errorCode(for: error)
            // Honour cancellation arriving during the rebuild — don't
            // schedule another attempt if the engine is being torn down.
            micRestartTask = nil
            if isStopping || status == .stopping || status == .idle || Task.isCancelled {
                return
            }
            // If the policy is already exhausted, surrender now. We
            // peek at the policy without bumping it again — the next
            // `restartMicPipeline` invocation would call `record` for
            // us, and we don't want to double-count this rebuild
            // failure.
            if micRecovery.backoff.isExhausted {
                await emit(.recoveryExhausted(reason: "rebuild:\(error.localizedDescription)"))
                await setStatus(.error)
                return
            }
            await scheduleMicRestart(
                reason: "rebuild:\(error.localizedDescription)",
                errorCode: nestedCode
            )
            return
        }

        // Restore status. If sys is still recovering, leave status at
        // `.recovering` until both pipelines are healthy.
        micRestartTask = nil
        await maybeRestoreRecordingStatus()
    }

    /// Restart the system-audio pipeline with bounded exponential backoff (U5).
    /// Mirror of `restartMicPipeline` operating on the sys-audio state.
    func restartSystemPipeline(reason: String, errorCode: String) async {
        await beginRecovering(reason: reason)
        let entryTime = Date()

        systemRecognizerTask?.cancel()
        systemRecognizerTask = nil
        await sysRecognizerHandle?.stop()
        sysRecognizerHandle = nil
        await systemAudioSource?.stop()
        await drainCapture(.systemAudio)
        systemAudioSource = nil

        let outcome = sysRecovery.backoff.record(error: errorCode)
        switch outcome {
        case .exhausted:
            await emit(.recoveryExhausted(reason: reason))
            await setStatus(.error)
            sysRestartTask = nil
            return
        case .delay(let duration):
            do {
                try await backoffSleep(duration)
            } catch {
                sysRestartTask = nil
                return
            }
        }

        if isStopping || status == .stopping || status == .idle || Task.isCancelled {
            sysRestartTask = nil
            return
        }

        let source = audioSourceFactory.makeSystemAudioSource()
        systemAudioSource = source
        // U8: re-wire the SCStream recovery delegate on the rebuilt source.
        if let recoverable = source as? SystemAudioSource {
            recoverable.recoveryDelegate = self
        }

        do {
            let (buffers, format) = try await source.start()
            let sysBuffers = tappedStream(buffers, format: format, isMic: false)
            let recognizer = try await speechRecognizerFactory.makeRecognizer(
                locale: currentLocale,
                format: format,
                source: .systemAudio,
                fastResults: lowLatencyTranscription
            )
            attach(recognizer, to: .systemAudio, buffers: sysBuffers)

            sysRecovery.restarted(after: Date().timeIntervalSince(entryTime))
        } catch SystemAudioError.noDisplaysAvailable {
            // #42 path-2: rebuild threw because `SCShareableContent`
            // reported no displays. The bounded backoff would burn
            // through the curve while the display is still gone and
            // then surrender — instead, park the sys pipeline and let
            // the `DisplayObserver` re-arm it when a display appears.
            sysRestartTask = nil
            if isStopping || status == .stopping || status == .idle || Task.isCancelled {
                return
            }
            await parkSystemPipelineUntilDisplay(
                reason: "rebuild:\(SystemAudioError.noDisplaysAvailable)"
            )
            return
        } catch {
            // A retry can encounter a different failure than the initial
            // bring-up. Apply the same display/permission classification
            // before scheduling another attempt.
            sysRestartTask = nil
            await handleSystemAudioBringUpFailure(error)
            return
        }

        sysRestartTask = nil
        await maybeRestoreRecordingStatus()
    }

    /// Transition into the `.recovering` status (idempotent — multiple
    /// concurrent restarts only emit one transition because the second
    /// call sees status already at `.recovering`).
    private func beginRecovering(reason: String) async {
        await emit(.recovering(reason: reason))
        if status != .recovering && status != .error {
            await setStatus(.recovering)
        }
    }

    /// After a successful restart, restore status to `.recording`
    /// unless another pipeline is still mid-restart or the engine has
    /// surrendered to `.error`.
    func maybeRestoreRecordingStatus() async {
        if status == .error { return }
        if micRestartTask != nil || sysRestartTask != nil { return }
        if isStopping || status == .stopping || status == .idle { return }
        await setStatus(.recording)

        // U10: if a `demarcate()` arrived while we were `.recovering`,
        // apply the boundary now that recovery completed. Failures here
        // are best-effort logged — the demarcate UX expects a successful
        // boundary, but a DB failure shouldn't take down the engine.
        if pendingDemarcate {
            pendingDemarcate = false
            do {
                _ = try await performDemarcate()
            } catch {
                await emit(.error(
                    "Queued demarcate failed: \(error.localizedDescription)",
                    isTransient: true
                ))
            }
        }
    }

    func recordRecoveryProgress(for source: AudioSourceType) async {
        switch source {
        case .microphone:
            micRecovery.finalized()
            if let gap = micRecovery.healedGap {
                await emit(.healed(gapSeconds: gap))
                micRecovery.didReportGap()
            }
        case .systemAudio:
            sysRecovery.finalized()
            if let gap = sysRecovery.healedGap {
                await emit(.healed(gapSeconds: gap))
                sysRecovery.didReportGap()
            }
        }
    }

    /// #76 Step 1 recovery: rebuild the production capture/transcription
    /// graph in place, reusing the existing U5 restart machinery instead of
    /// a synthetic health path. This restarts the mic pipeline and, when
    /// system audio is enabled and not parked for no-display, the sys pipeline.
    public func restartCaptureForHealthPulse(reason: String) async throws {
        await waitForSwitch()
        guard status == .recording || status == .recovering || status == .error else {
            throw RecordingEngineError.notRecording
        }
        guard currentSession != nil else {
            throw RecordingEngineError.notRecording
        }

        if micRestartTask == nil {
            await scheduleMicRestart(reason: reason, errorCode: "health_pulse")
        }
        if isSystemAudioEnabled && !sysParkedAwaitingDisplay && sysRestartTask == nil {
            await scheduleSysRestart(reason: reason, errorCode: "health_pulse")
        }

        let deadline = Date().addingTimeInterval(10)
        while (micRestartTask != nil || sysRestartTask != nil) && Date() < deadline {
            try await Task.sleep(for: .milliseconds(50))
        }
        if micRestartTask != nil || sysRestartTask != nil {
            throw RecordingEngineError.audioSourceFailed("health pulse capture recovery timed out")
        }
        if status == .error {
            throw RecordingEngineError.audioSourceFailed("health pulse capture recovery surrendered")
        }
    }
}
