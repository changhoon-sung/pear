import AVFoundation
import Foundation

extension RecordingEngine {
    /// Bring up mic + (optional) system audio pipelines around an
    /// already-acquired `Session`. Extracted from `start(...)` so the
    /// auto-start path (`recoverOrphansAndAutoStart`) can reuse the
    /// pipeline-bringup machinery with a session created by
    /// `repository.recoverOrphansAndOpenFresh()` instead of
    /// `repository.createSession()`.
    ///
    /// Caller invariants:
    /// - Status has already been transitioned to `.starting`.
    /// - Permissions have already been checked.
    /// - The session row already exists in the repository.
    ///
    /// Postconditions on success: status is `.recording`, all engine
    /// pipeline state is initialized.
    /// Postconditions on failure: cleanup runs, status transitions to `.error`,
    /// and an audio-source error is thrown. The session row in the DB is
    /// NOT rolled back — the caller decides whether to leave it active or
    /// close it.
    func bringUpPipelines(
        session: Session,
        locale: Locale,
        device: String?,
        systemAudio: Bool
    ) async throws -> Session {
        // Snapshot before anything can surrender. Read again at the tail
        // to decide whether this rebuild is allowed to claim `.recording`.
        let entryErrorEpoch = errorEpoch
        currentSession = session
        currentDevice = device
        currentLocale = locale
        // Status should reflect earlier commits if we are resuming a session.
        // The repository assigns sequence numbers atomically on append.
        segmentCount = (try? await repository.maxSegmentSequence(for: session.id)) ?? 0

        // Diarization (#56): the audio streams are (re)created on each
        // bring-up, so rewind the per-source PCM history + capture clock.
        // Any pre-restart audio is non-contiguous with what follows and is
        // intentionally discarded.
        await microphoneSpeakers.ring.reset()
        await systemSpeakers.ring.reset()
        // U6: capture the device UID at this bring-up so the next wake
        // / config-change can compare against it for the heal rule.
        lastDeviceUID = captureDeviceUID(observed: deviceUIDProvider())

        // Start microphone
        do {
            let (buffers, format, stopMic) = try await audioSourceFactory.makeMicrophoneSource(device: device)
            micStopClosure = stopMic
            // #104: a fresh pipeline gets a fresh silence window.
            micSilenceWatchdog.reset()
            // U7: remember the format so the device-change handler can
            // distinguish "format changed within same device" from
            // "neither changed."
            lastMicFormat = format

            // Wrap buffer stream to compute mic levels as buffers pass through
            let micBuffers = tappedStream(buffers, format: format, isMic: true)

            // Start level throttle (emits audioLevel events at 10Hz)
            startLevelThrottle()
            // Build/refresh diarization schedulers wired to the just-reset
            // ring buffers; the tick task is created on the first bring-up.
            startDiarizationScheduler()

            let recognizer = try await speechRecognizerFactory.makeRecognizer(locale: locale, format: format, source: .microphone, fastResults: lowLatencyTranscription)
            attach(recognizer, to: .microphone, buffers: micBuffers)
        } catch {
            await cleanup()
            await setStatus(.error)
            await emit(.error("Audio source failed: \(error.localizedDescription)", isTransient: false))
            throw RecordingEngineError.audioSourceFailed(error.localizedDescription)
        }

        // Start system audio if requested
        if systemAudio {
            await startSystemAudio(locale: locale)
        }
        isSystemAudioEnabled = systemAudio

        // U10: remember the device + system-audio configuration so a
        // post-pause `resume()` re-builds against the same selection.
        // Placed AFTER the setStatus to keep the U10 state writes off
        // any error paths.
        lastUsedDevice = device
        lastUsedSystemAudio = systemAudio

        // Guarded for the same reason `maybeRestoreRecordingStatus`
        // guards: the system-audio bring-up can surrender inline —
        // `handleSystemAudioBringUpFailure` awaits
        // `handleSystemAudioPermissionRevoked()`, which sets `.error`
        // before `startSystemAudio` returns. Overwriting that with
        // `.recording` would leave the engine claiming to record while
        // the sys pipeline is torn down and no observer can re-arm it,
        // since `handleDisplayBecameAvailable()` refuses to act on a
        // pipeline that was never parked. The mic path never reaches
        // here in `.error`; it throws instead.
        //
        // The test is the *epoch*, not the status. Gating on
        // `status != .error` also blocked the bring-up that runs on wake
        // out of a pre-existing `.error` (#109): the pipelines rebuild
        // successfully, but the engine keeps reporting `error`, emits no
        // `statusChanged` for any client to correct itself against, and
        // never re-takes the power assertion — so the machine is free to
        // sleep again while capture is live. Reaching this line is
        // positive evidence that the pipelines are up, and an unchanged
        // epoch says no new surrender happened on the way here, so the
        // earlier error is resolved.
        if errorEpoch == entryErrorEpoch {
            await setStatus(.recording)
        }
        return session
    }

    /// Stop both inputs first, then let the recognizers publish any tail
    /// finals while the closing session is still available to the consumers.
    func finishCapture() async {
        await micStopClosure?()
        micStopClosure = nil
        await systemAudioSource?.stop()
        systemAudioSource = nil
        await drainCapture(.microphone)
        await drainCapture(.systemAudio)
        await micRecognizerHandle?.stop()
        await sysRecognizerHandle?.stop()
        await recognizerTask?.value
        await systemRecognizerTask?.value
        recognizerTask = nil
        systemRecognizerTask = nil
        micRecognizerHandle = nil
        sysRecognizerHandle = nil
        await finishSplitSessions()
    }

    // Stop finishes the source stream. Drain its PCM tail before releasing
    // the session, even if the recognizer was cancelled or never emitted.
    func drainCapture(_ source: AudioSourceType) async {
        recognitionFeeds.removeValue(forKey: source)
        let task = captureTasks.removeValue(forKey: source)
        await task?.value
    }

    /// Stop both capture pipelines and wait until they have stopped:
    /// recognizer consumers, recognizer handles, the mic source, the
    /// system-audio source, and the level throttle. Each `await` returns
    /// only after the underlying handle or closure has finished its
    /// teardown. Shared by `handleSystemWillSleep()` and #109's recovery
    /// attempt, which must clear whatever pipeline survived a one-sided
    /// surrender before rebuilding both.
    func tearDownCapturePipelines() async {
        recognizerTask?.cancel()
        recognizerTask = nil
        await micRecognizerHandle?.stop()
        micRecognizerHandle = nil
        await micStopClosure?()
        await drainCapture(.microphone)
        micStopClosure = nil

        systemRecognizerTask?.cancel()
        systemRecognizerTask = nil
        await sysRecognizerHandle?.stop()
        sysRecognizerHandle = nil
        await systemAudioSource?.stop()
        await drainCapture(.systemAudio)
        systemAudioSource = nil

        levelThrottleTask?.cancel()
        levelThrottleTask = nil
        await finishSplitSessions()
    }

    func attach(_ recognizer: SpeechRecognizerHandle, to source: AudioSourceType,
                buffers: AsyncStream<AVAudioPCMBuffer>, offset: TimeInterval = 0) {
        let results = recognizer.transcribe(buffers: buffers)
        let task = Task { [weak self] in
            do {
                for try await result in results {
                    await self?.handleRecognizerResult(result, offset: offset)
                }
            } catch {
                await self?.handleRecognizerError(error, source: source)
            }
        }
        switch source {
        case .microphone:
            micRecognizerHandle = recognizer
            recognizerTask = task
        case .systemAudio:
            sysRecognizerHandle = recognizer
            systemRecognizerTask = task
        }
    }
}
