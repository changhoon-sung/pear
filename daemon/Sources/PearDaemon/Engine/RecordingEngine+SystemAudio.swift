import Foundation

extension RecordingEngine {
    func startSystemAudio(locale: Locale) async {
        // #42: a re-arm from `handleDisplayBecameAvailable()` lands here
        // too. Clear the parked flag eagerly so a concurrent display
        // event during the bring-up doesn't double-fire.
        sysParkedAwaitingDisplay = false

        let source = audioSourceFactory.makeSystemAudioSource()
        systemAudioSource = source
        // U8: wire the SCStream recovery delegate so error-code-aware
        // recovery flows back through the engine. Production source is
        // `SystemAudioSource`; mocks (e.g. `MockAudioSource`) are not
        // required to support recovery delegation — the SCStream
        // delegate path is exercised directly in
        // `SystemAudioSourceTests` against synthetic NSErrors.
        if let recoverable = source as? SystemAudioSource {
            recoverable.recoveryDelegate = self
        }

        do {
            let (buffers, format) = try await source.start()

            let sysBuffers = tappedStream(buffers, format: format, isMic: false)

            let recognizer = try await speechRecognizerFactory.makeRecognizer(locale: locale, format: format, source: .systemAudio, fastResults: lowLatencyTranscription)
            attach(recognizer, to: .systemAudio, buffers: sysBuffers)
        } catch SystemAudioError.noDisplaysAvailable {
            // #42 path-2: no display attached at first sys bring-up.
            // Park the sys pipeline; the DisplayObserver re-arms it
            // when a display reappears. Mic continues capturing.
            systemAudioSource = nil
            await parkSystemPipelineUntilDisplay(
                reason: "startSystemAudio:\(SystemAudioError.noDisplaysAvailable)"
            )
        } catch {
            await handleSystemAudioBringUpFailure(error)
        }
    }

    /// Route a `startSystemAudio` bring-up failure through the same
    /// classifier the SCStream delegate path and `restartSystemPipeline`
    /// already use.
    ///
    /// Before this existed, every throw that was not the typed
    /// `SystemAudioError.noDisplaysAvailable` fell into a bare `catch`
    /// that emitted a transient error and returned. That left the sys
    /// pipeline unrecoverable by *any* observer:
    /// `sysParkedAwaitingDisplay` is cleared eagerly at the top of the
    /// bring-up, so `handleDisplayBecameAvailable()` bails at its first
    /// guard; no `sysRestartTask` is scheduled, so nothing retries; and
    /// `isSystemAudioEnabled` keeps reporting system audio as on.
    /// `restartSystemPipeline` learned this in the PR #35 review
    /// (issue 4) — the bring-up path had not.
    ///
    /// Lid-close then lid-open is the trigger. Lid-close empties the
    /// display list and parks correctly. Lid-open re-arms while the
    /// display is still settling, so ScreenCaptureKit fails, the bring-up
    /// stranded itself here, and the park flag it had just cleared meant
    /// no later display event could rescue it. The mic, on its own
    /// pipeline, kept working — which is why this reads as "system audio
    /// stopped" rather than "recording broke".
    func handleSystemAudioBringUpFailure(_ error: Error) async {
        if isStopping || status == .stopping || status == .idle || Task.isCancelled {
            return
        }

        // A source reporting its permission as denied is terminal:
        // neither a retry nor a display event clears a revoked grant,
        // so surface the load-bearing token instead of a transient
        // error string. Checked ahead of the switch because this is a
        // plain Swift enum, not an SCStream-domain error.
        //
        // `SystemAudioSource` no longer throws this — a real denial
        // arrives as SCStream `userDeclined` and is handled by the
        // `.permissionRevoked` arm below. This remains the contract for
        // any other `AudioSource` that reports denial directly.
        if let sysError = error as? SystemAudioError, sysError == .permissionDenied {
            await handleSystemAudioPermissionRevoked()
            return
        }

        switch SystemAudioErrorClassifier.classify(error) {
        case .parkUntilDisplay:
            // Same destination as the typed `noDisplaysAvailable` catch
            // above, reached when ScreenCaptureKit reports the missing
            // display as `-3815 noCaptureSource` instead.
            await parkSystemPipelineUntilDisplay(reason: "startSystemAudio:\(error)")

        case .permissionRevoked:
            await handleSystemAudioPermissionRevoked()

        case .ignore, .retry:
            // `.ignore` means something different here than it does on
            // the delegate path. There, it is a stream that stopped for
            // a reason we caused and can disregard because the pipeline
            // is otherwise intact. Here the bring-up produced no working
            // source at all, so disregarding it would leave exactly the
            // dead-but-enabled pipeline this function exists to prevent.
            // Both classifications get the bounded retry.
            await emit(.error("System audio failed: \(error)", isTransient: true))

            // An in-flight restart rebuilds against current state;
            // scheduling a second would only race it. Mirrors the gate
            // in `handleSystemAudioRetry`.
            if sysRestartTask != nil { return }

            if sysRecovery.backoff.isExhausted {
                await emit(.recoveryExhausted(
                    reason: "startSystemAudio:\(error.localizedDescription)"
                ))
                await setStatus(.error)
                return
            }

            // Teardown of the failed source is left to
            // `restartSystemPipeline`, which stops it before rebuilding.
            // Niling it here instead would make that stop a no-op and
            // strand a partially-constructed SCStream.
            await scheduleSysRestart(
                reason: "startSystemAudio:\(error.localizedDescription)",
                errorCode: errorCode(for: error)
            )
        }
    }
}

// MARK: - DisplayEventTarget conformance (#42)

/// `RecordingEngine` is the `DisplayEventTarget` for `DisplayObserver`.
/// Trampolines the trailing-edge "display became available" event into
/// the actor's isolated `handleDisplayBecameAvailable()`, which re-arms
/// a parked sys pipeline (if any) per #42.
extension RecordingEngine: DisplayEventTarget {
    public nonisolated func displayBecameAvailable() async {
        await handleDisplayBecameAvailable()
    }
}

// MARK: - SystemAudioRecoveryDelegate conformance (U8)

/// `RecordingEngine` is the `SystemAudioRecoveryDelegate` for
/// `SystemAudioSource`. The SCStream's delegate callback runs on its
/// own internal queue; both methods are `async` and trampoline back
/// onto the actor's isolation domain via the actor-isolated
/// `handleSystemAudio*` implementations.
extension RecordingEngine: SystemAudioRecoveryDelegate {

    /// Called by `SystemAudioSource.stream(_:didStopWithError:)` after
    /// classifying a transient SCStream error. Routes through U5's
    /// `restartSystemPipeline(reason:errorCode:)` so the bounded
    /// backoff handles wait + rebuild + surrender semantics. The
    /// `errorCode` is the `domain#code` backoff key that
    /// `BackoffPolicy` uses for "same-error" tracking.
    public nonisolated func systemAudioRequestsRetry(errorCode: String, reason: String) async {
        await handleSystemAudioRetry(errorCode: errorCode, reason: reason)
    }

    /// Called by `SystemAudioSource.stream(_:didStopWithError:)` after
    /// classifying `userDeclined` (Screen Recording TCC revocation).
    /// Emits a non-transient `recoveryExhausted` event with the
    /// load-bearing `MIC_OR_SCREEN_PERMISSION_REVOKED` token,
    /// transitions to `.error`, does NOT retry.
    public nonisolated func systemAudioPermissionRevoked() async {
        await handleSystemAudioPermissionRevoked()
    }

    /// #42: Called by `SystemAudioSource.stream(_:didStopWithError:)`
    /// after classifying `-3815 noCaptureSource` (no display attached).
    /// Stimulus-driven, not transient — park the sys pipeline and wait
    /// for `DisplayObserver` to fire `displayBecameAvailable()`. Mic
    /// pipeline is untouched.
    public nonisolated func systemAudioParkedUntilDisplay(reason: String) async {
        await parkSystemPipelineUntilDisplay(reason: reason)
    }
}

extension RecordingEngine {

    /// Actor-isolated handler for SCStream-driven retry requests. Drops
    /// the request if a sys restart is already in flight (the in-flight
    /// restart will rebuild against the freshly-classified failure
    /// state) or if the engine is mid-teardown.
    func handleSystemAudioRetry(errorCode: String, reason: String) async {
        if isStopping || status == .stopping || status == .idle { return }
        if sysRestartTask != nil { return }
        await scheduleSysRestart(reason: reason, errorCode: errorCode)
    }

    /// Actor-isolated handler for SCStream `userDeclined` (TCC
    /// revocation). Mirrors `handleMicrophonePermissionRevoked` in
    /// shape: tear down the sys pipeline, emit the load-bearing
    /// recoveryExhausted event, transition to `.error`. Mic
    /// pipeline is unaffected — engine isolation between mic and sys
    /// is preserved.
    func handleSystemAudioPermissionRevoked() async {
        // Cancel any in-flight sys restart.
        sysRestartTask?.cancel()
        sysRestartTask = nil

        systemRecognizerTask?.cancel()
        systemRecognizerTask = nil
        await sysRecognizerHandle?.stop()
        sysRecognizerHandle = nil
        await systemAudioSource?.stop()
        await drainCapture(.systemAudio)
        systemAudioSource = nil

        await emit(.recoveryExhausted(reason: micOrScreenPermissionRevokedToken))
        await setStatus(.error)
        lastSurrenderWasPermission = true
    }

    /// #42: park the sys pipeline because no display is attached.
    /// Tears down the sys pipeline, cancels any in-flight sys restart,
    /// emits a transient `.error` carrying the load-bearing
    /// `SYSTEM_AUDIO_PARKED_NO_DISPLAY` token, and resets the sys
    /// backoff so the eventual re-arm has a fresh budget.
    ///
    /// Engine status stays at `.recording` (mic pipeline keeps
    /// capturing). If we were mid-`.recovering` from an unrelated path,
    /// `maybeRestoreRecordingStatus()` flips us back since the sys
    /// restart task is now nil.
    ///
    /// Idempotent: a second call while already parked tears down again
    /// (no-op on already-nil refs) and re-emits the token so the TUI
    /// can re-surface the indicator after a `/clear`-style reconnect.
    func parkSystemPipelineUntilDisplay(reason: String) async {
        if isStopping || status == .stopping || status == .idle { return }

        // Cancel any in-flight sys restart. We do NOT await its `.value`
        // here because this method is itself frequently invoked from
        // within the sys-restart task (`restartSystemPipeline` catch
        // block) — awaiting our own task would deadlock. The task will
        // observe `sysRestartTask == nil` and return cleanly.
        sysRestartTask?.cancel()
        sysRestartTask = nil

        // Tear down whatever the sys pipeline left behind. All four are
        // idempotent — nil refs are no-ops.
        systemRecognizerTask?.cancel()
        systemRecognizerTask = nil
        await sysRecognizerHandle?.stop()
        sysRecognizerHandle = nil
        await systemAudioSource?.stop()
        await drainCapture(.systemAudio)
        systemAudioSource = nil

        // Fresh budget for the eventual re-arm — when the display
        // reappears we want the rebuild to run immediately, not under
        // the surrender threshold inherited from a prior burst.
        sysRecovery = SourceRecovery()

        sysParkedAwaitingDisplay = true

        // Surface a transient (non-fatal) error so the TUI can show a
        // distinct "waiting for display" indicator. The token is
        // load-bearing — the TUI matches on it the same way it does
        // `MIC_OR_SCREEN_PERMISSION_REVOKED`.
        await emit(.error(
            "\(RecordingEngine.systemAudioParkedNoDisplayToken):\(reason)",
            isTransient: true
        ))

        // If we were `.recovering` from this very path, restore
        // `.recording` because the mic pipeline is still healthy and
        // there is no longer a sys restart task to wait on.
        await maybeRestoreRecordingStatus()
    }

    /// #42: invoked by `DisplayObserver` after the trailing-edge of a
    /// screen-parameters burst when at least one display is present.
    /// If the sys pipeline is parked and the engine is in a state that
    /// can re-arm, rebuild it via `startSystemAudio(locale:)`. Otherwise
    /// no-op (same gate shape as `handleAudioDeviceChange`).
    func handleDisplayBecameAvailable() async {
        await waitForSwitch()
        // Not parked → nothing to do. Display reconfigurations during
        // normal recording are uninteresting; the SCStream owns its
        // own display attachment.
        guard sysParkedAwaitingDisplay else { return }

        // Engine is being torn down or has surrendered: leave the flag
        // alone, the next `start()` will reset it.
        if isStopping || status == .stopping || status == .idle || status == .paused || status == .error {
            return
        }

        // Drop if a sys restart is already in flight — the in-flight
        // task will rebuild against the now-available display. Mirrors
        // `handleAudioDeviceChange`'s in-flight gate.
        if sysRestartTask != nil { return }

        // No session means there's no pipeline to attach the new sys
        // capture to. The next `start()` / `resume()` will bring up sys
        // fresh.
        guard currentSession != nil else {
            sysParkedAwaitingDisplay = false
            return
        }

        // Only re-arm if the user originally requested system audio.
        // The flag is reset at the top of `startSystemAudio` to handle
        // the race where another event fires concurrently.
        guard isSystemAudioEnabled else {
            sysParkedAwaitingDisplay = false
            return
        }

        await emit(.recovering(reason: "display:available"))
        await startSystemAudio(locale: currentLocale)
        await maybeRestoreRecordingStatus()
    }
}
