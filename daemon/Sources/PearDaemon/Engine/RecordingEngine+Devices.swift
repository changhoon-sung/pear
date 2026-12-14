import AVFoundation
import Foundation

extension RecordingEngine {
    /// List the machine's audio input devices.
    ///
    /// The names returned here are exactly what `start(device:)` accepts
    /// (#104). Before this, the method was a stub returning `[]`, so
    /// `{"cmd":"devices"}` gave a client no way to discover a valid
    /// device name.
    public func availableDevices() async -> [AudioDevice] {
        let defaultUID = deviceEnumerator.defaultInputUID()
        return deviceEnumerator.inputDevices().map { device in
            AudioDevice(
                id: device.uid,
                name: device.name,
                isDefault: device.uid == defaultUID
            )
        }
    }

    /// Current cached mic format from the last successful pipeline
    /// bring-up. Used by `AudioDeviceObserver`'s `formatProvider`
    /// closure so the trailing-edge fire compares against the engine's
    /// real current format instead of always-nil — without this, U7's
    /// "same UID + same format" cheap-restart optimization never fires
    /// (lastMicFormat is non-nil after start, the provider always
    /// returns nil → comparison always reports a format mismatch).
    /// See PR #35 review (issue 5).
    public func currentMicFormat() -> AVAudioFormat? {
        lastMicFormat
    }

    // MARK: - Sleep/Wake Handlers

    /// Called on `kIOMessageSystemWillSleep` (wired via
    /// `PowerManagementObserver`). Drains pipelines, persists in-flight
    /// segments, releases the power assertion, and stamps
    /// `gapStartedAt`. The heal rule decision is deferred to wake.
    ///
    /// **Ordering invariant (load-bearing — see plan's "Power-assertion
    /// ordering (U6 test)" section):** the call sequence inside this
    /// method MUST be (1) stop pipelines and confirm stopped, (2) release
    /// the power assertion, (3) return to caller (which then invokes
    /// `IOAllowPowerChange`). This closes the race where a still-active
    /// mic pipeline could capture audio after the power assertion is
    /// released but before the system actually sleeps.
    ///
    /// Cleanup is unconditional — runs even from `.error` state.
    public func handleSystemWillSleep() async {
        await waitForSwitch()
        lifecycleCommandsInFlight += 1
        defer { lifecycleCommandsInFlight -= 1 }

        if status == .paused {
            return
        }

        // #109: the recovery timer must not fire across the sleep (the
        // status does not change here when already `.error`, so
        // `setStatus` would not cancel it), and an attempt suspended
        // mid-bring-up must finish before the teardown below, or it would
        // resume after it with capture running. Wake re-arms the loop.
        await cancelErrorRecoveryAndWait()
        lifecycleGeneration += 1

        // Stamp the gap moment before tearing anything down so the wake
        // handler can compute the elapsed time accurately.
        gapStartedAt = nowProvider()

        // Cancel any in-flight restart tasks. Their `Task.sleep(for:)`
        // raises CancellationError and the loop returns early without
        // re-arming a rebuild attempt during sleep.
        micRestartTask?.cancel()
        micRestartTask = nil
        sysRestartTask?.cancel()
        sysRestartTask = nil

        // (1) Stop pipelines and confirm stopped. Each `await` returns
        // only after the underlying handle / closure has finished its
        // teardown.
        await tearDownCapturePipelines()

        // (2) Release the power assertion AFTER pipelines confirm
        // stopped. Releasing is idempotent — the .recording -> .recovering
        // transition below would also release it if we hadn't already.
        powerAssertion.release()

        // Transition to `.recovering` to reflect the sleep gap. We don't
        // close the session here — the heal rule decides on wake whether
        // to reuse or roll over.
        if status != .error && status != .idle && status != .stopping {
            await setStatus(.recovering)
        }

        // (3) Caller (PowerManagementObserver) calls IOAllowPowerChange
        // next.
    }

    /// Called on `kIOMessageSystemHasPoweredOn` (wired via
    /// `PowerManagementObserver`). Computes the gap, applies the heal
    /// rule, and brings up pipelines around either the surviving session
    /// (reuse) or a fresh one (rollover). Re-acquires the power
    /// assertion via the `.recording` status transition.
    public func handleSystemDidWake() async {
        // #109: willSleep cancelled the recovery loop. Every exit below
        // re-arms it if the engine is still in `.error`, whether the wake
        // had nothing to rebuild or the rebuild surrendered again.
        defer { armErrorRecoveryLoopIfNeeded() }

        // No-op safety: if we never entered `.recording` (e.g., engine
        // was idle before sleep, paused, or error-with-no-session), we
        // have nothing to bring back up. This guards the test scenario
        // where `handleSystemDidWake` is invoked on an idle engine.
        guard let gapStarted = gapStartedAt else {
            // Wake without a prior willSleep — nothing to do.
            return
        }
        gapStartedAt = nil

        // Wake may restore an interrupted recording, never start a stopped one.
        guard status != .paused && status != .idle else { return }

        guard let session = currentSession else {
            // No session to rebuild around. A surrender into `.error`
            // deliberately keeps `currentSession` (see its declaration),
            // so reaching here means the session was closed by `stop()`,
            // `pause()`, or a `cleanup()` — there is nothing to resume
            // and an explicit `start` is required.
            return
        }

        // A wake is a full rebuild, so it gets a full retry budget, for
        // the same reason `start()` and `resume()` reset here: a prior
        // surrender leaves `isExhausted == true`, and the first
        // post-wake hiccup would short-circuit straight back to
        // `recoveryExhausted` against a budget spent before the sleep.
        resetRetryBudgets()

        let gap = nowProvider().timeIntervalSince(gapStarted)
        _ = await rebuildAfterGap(
            session: session,
            gap: gap,
            reasonPrefix: "wake",
            failureLabel: "Wake"
        )
        scheduleWakeHealthPulseIfRecording()
    }

    /// #76: a wake that brought capture back up asks for one real-audio
    /// health pulse. The relay drops it unless automatic pulses are opted
    /// in, and the coordinator debounces it.
    private func scheduleWakeHealthPulseIfRecording() {
        if status == .recording {
            healthPulseTrigger(.wakeFromSleep)
        }
    }

    // MARK: - Device-Change Handler

    /// Called by `AudioDeviceObserver` after a 250ms-debounced burst
    /// of `AVAudioEngine.configurationChangeNotification` events
    /// settles. Compares the post-debounce device UID and format
    /// against the cached values from the last successful pipeline
    /// bring-up and routes through the appropriate path:
    ///
    /// - **Same UID + same format** → cheap restart only. The
    ///   AVAudioEngine has internally torn down (per Apple's docs the
    ///   engine has already stopped by the time we receive the
    ///   notification), so we still rebuild via U5's
    ///   `restartMicPipeline`, but we do NOT invoke the heal rule.
    ///   The first segment after rebuild gets `heal_marker =
    ///   "after_gap:Ns"` per U5's machinery — that's the existing
    ///   transient-restart behavior, not a heal-rule outcome.
    ///
    /// - **Different UID OR different format** → restart + heal rule.
    ///   The heal rule's "device change → rollover" branch kicks in
    ///   on UID mismatch; on format-only mismatch with same UID, the
    ///   gap will be < 30s so the rule's `reuseSession` branch fires
    ///   and the next segment carries a heal marker. The restart
    ///   itself routes through U5's machinery.
    ///
    /// **Concurrency:** This runs on the actor, serialized against
    /// recognizer-error-driven restarts and sleep/wake handlers. A
    /// device-change arriving while a restart is already in flight
    /// is dropped (the in-flight restart will rebuild against the
    /// post-change device anyway). A device-change arriving while
    /// the engine is `.idle`, `.stopping`, or stopped is a no-op.
    public func handleAudioDeviceChange(deviceUID: String?, format: AVAudioFormat?) async {
        await waitForSwitch()
        // No-op safety: device-change events arriving outside an
        // active recording are uninteresting (no pipeline to
        // rebuild). Same gating as recognizer-error.
        if isStopping || status == .stopping || status == .idle {
            return
        }
        // #109: in `.error` the U5 path below can only re-surrender (its
        // policy is exhausted), emitting another `recoveryExhausted` and
        // changing nothing. A full rebuild is the only way out, and a new
        // device or a re-plugged mic is a good moment to try one. The rate
        // limit inside keeps headset renegotiation churn (#118) to one
        // rebuild per interval. With the interval disabled, device changes
        // in `.error` behave exactly as before.
        if status == .error && errorRecoveryInterval > .zero {
            await attemptErrorRecovery(trigger: .deviceChange)
            return
        }
        // Drop duplicates while a mic restart is already running —
        // the in-flight restart will rebuild against whatever the
        // current default-input device is when it lands.
        if micRestartTask != nil { return }
        // No active session means there's no mic pipeline to rebuild.
        guard currentSession != nil else { return }

        // Decide the path. Per the plan's "Key Technical Decisions":
        // > Compare device UID before/after to distinguish "device
        // > changed" (full session-rollover candidate) from "format
        // > changed within same device" (cheaper re-tap path; still
        // > triggers heal rule because format affects the analyzer).
        let cachedUID = lastDeviceUID
        let cachedFormat = lastMicFormat

        // #104: a pinned session is not affected by the system default
        // moving, so compare against what we are actually capturing.
        let observedUID = captureDeviceUID(observed: deviceUID)

        let sameUID = (observedUID == cachedUID)
        let sameFormat = formatsEqual(format, cachedFormat)
        let needsHealRule = !sameUID || !sameFormat

        // Stamp gap entry so the heal rule (if invoked below) sees a
        // realistic time-since-engine-stopped. The AVAudioEngine has
        // already stopped by the time the notification arrives, so we
        // approximate "engine stopped" with "now."
        let gapEntry = nowProvider()

        // Build a reason string the TUI surfaces via the
        // .recovering(reason:) event.
        let reason: String
        if !sameUID {
            reason = "device-change:uid:\(observedUID ?? "nil")"
        } else if !sameFormat {
            reason = "device-change:format"
        } else {
            reason = "device-change:retap"
        }

        // Always go through U5's mic-restart machinery. The restart
        // path tears down the recognizer, runs the (zero-or-short)
        // backoff, and rebuilds via the audio source factory — which
        // owns the new MicrophoneAudioSource + fresh AVAudioEngine.
        await scheduleMicRestart(reason: reason, errorCode: "device_change")

        // Wait for the restart to land before evaluating the heal
        // rule. The restart task we just scheduled will clear
        // micRestartTask on success. We poll the actor's own state
        // (cheap — same actor) up to a short ceiling; if the restart
        // is still going past the ceiling, we punt and let the U5
        // exhaustion path own the outcome.
        let pollDeadline = Date().addingTimeInterval(5.0)
        while micRestartTask != nil && Date() < pollDeadline {
            try? await Task.sleep(for: .milliseconds(20))
        }

        guard needsHealRule else {
            // Cheap re-tap path — restart already ran via U5 (which
            // staged its own `after_gap:Ns` heal marker). No heal-rule
            // invocation, no session boundary change.
            if status == .recording {
                healthPulseTrigger(.defaultInputChanged)
            }
            return
        }

        // Engine surrendered? Heal rule has nothing to act on.
        if status == .error { return }

        let gap = nowProvider().timeIntervalSince(gapEntry)
        let outcome = HealRule.decide(
            gap: gap,
            deviceUID: observedUID,
            lastDeviceUID: cachedUID,
            thresholdSeconds: healThresholdSeconds
        )

        switch outcome {
        case .reuseSession(let healMarker):
            // U5's restart machinery already staged a heal marker on
            // the rebuilt mic pipeline. Replace it with the heal-rule's
            // marker so the segment carries the rule's authoritative
            // value (typically the same `after_gap:Ns` string, but the
            // rule is the source of truth for the format).
            micRecovery.stage(marker: healMarker, gap: gap)

        case .rollover:
            // UID changed → close current session as `interrupted`
            // and open a fresh active session. Mirrors the wake
            // rollover path: `sweepActiveOrphans()` marks any active
            // session (the current one) as `interrupted`, then
            // `openFreshSession` creates a new active row.
            guard currentSession != nil else { return }
            do {
                let sweptIds = try await repository.sweepActiveOrphans()
                let fresh = try await repository.openFreshSession(locale: currentLocale)
                currentSession = fresh
                // Reset segment counter for the fresh session.
                segmentCount = 0
                // Clear any pending mic heal-marker — the new session
                // does not carry one (per HealRule contract).
                micRecovery.clearGap()

                // U12: prune the just-closed session(s) if empty. Done
                // AFTER currentSession is replaced so a concurrent path
                // referencing currentSession sees the fresh row.
                for sweptId in sweptIds {
                    await dedupAndMaybePrune(sessionId: sweptId)
                }
                // Surface the rollover to the TUI.
                await emit(.healed(gapSeconds: gap))
            } catch {
                await emit(.error(
                    "Device-change rollover failed: \(error.localizedDescription)",
                    isTransient: false
                ))
            }
        }

        if status == .recording {
            healthPulseTrigger(.defaultInputChanged)
        }
    }

    /// The UID of the device the mic pipeline is actually capturing from.
    ///
    /// An unpinned session follows the system default input, so the
    /// observed UID is the answer — the historical behavior. A session
    /// pinned to a specific device (#104) is different: switching the
    /// *system default* to something else changes nothing about what
    /// pear is recording, and treating that as a device change would
    /// roll the session over for no reason.
    ///
    /// If the pinned device has gone away, the observed UID stands. That
    /// really is a change, and the heal rule should see it.
    func captureDeviceUID(observed: String?) -> String? {
        guard let requested = currentDevice?.trimmingCharacters(in: .whitespacesAndNewlines),
              !requested.isEmpty else {
            return observed
        }
        return AudioInputDeviceResolver
            .resolve(requested, in: deviceEnumerator.inputDevices())?.uid ?? observed
    }

    /// Compare two `AVAudioFormat` values for the purposes of the
    /// device-change handler. Two `nil` formats compare equal (both
    /// "unknown"). Otherwise we compare sample rate, channel count,
    /// and common format — these are the dimensions the analyzer
    /// cares about for the pipeline rebuild decision.
    private nonisolated func formatsEqual(_ a: AVAudioFormat?, _ b: AVAudioFormat?) -> Bool {
        if a == nil && b == nil { return true }
        guard let a, let b else { return false }
        return a.sampleRate == b.sampleRate
            && a.channelCount == b.channelCount
            && a.commonFormat == b.commonFormat
    }
}

// MARK: - PowerEventTarget conformance (U6)

/// `RecordingEngine` is the `PowerEventTarget` for
/// `PowerManagementObserver`. Both methods are `async`, satisfied
/// directly by the actor's isolated implementations.
extension RecordingEngine: PowerEventTarget {
    public nonisolated func systemWillSleep() async {
        await handleSystemWillSleep()
    }

    public nonisolated func systemDidWake() async {
        await handleSystemDidWake()
    }
}

// MARK: - AudioDeviceEventTarget conformance (U7)

/// `RecordingEngine` is the `AudioDeviceEventTarget` for
/// `AudioDeviceObserver`. The protocol method is `async`, satisfied
/// directly by the actor's isolated `handleAudioDeviceChange(...)`.
extension RecordingEngine: AudioDeviceEventTarget {
    public nonisolated func audioConfigurationChanged(deviceUID: String?, format: AVAudioFormat?) async {
        await handleAudioDeviceChange(deviceUID: deviceUID, format: format)
    }
}
