import AVFoundation
import Foundation

private enum ConfigError: LocalizedError {
    case invalidDuration, unavailable

    var errorDescription: String? {
        switch self {
        case .invalidDuration: return "Minimum length must be a nonnegative number of seconds."
        case .unavailable: return "Cannot save recording settings."
        }
    }
}

extension RecordingEngine {
    func configureMinimumDuration(_ seconds: TimeInterval) throws {
        guard lifecycleCommandsInFlight == 0 else { throw RecordingEngineError.alreadyRecording }
        guard seconds.isFinite && seconds >= 0 else { throw ConfigError.invalidDuration }
        try saveMinimumDuration(seconds)
    }

    // A deletion rule must be saved successfully before it can affect capture.
    private func saveMinimumDuration(_ seconds: TimeInterval,
                                     updating change: (inout PearSettings) -> Void = { _ in }) throws {
        guard let settingsStore else { throw ConfigError.unavailable }
        var settings = try settingsStore.load()
        settings.emptySessionMinDurationSeconds = seconds
        change(&settings)
        try settingsStore.save(settings)
        emptySessionMinDurationSeconds = seconds
    }

    /// Prepare replacements before detaching anything. An input-only change
    /// leaves even the microphone recognizer (including its partial) untouched.
    func reconfigure(locale requested: Locale?, device requestedDevice: String?,
                     systemAudio: Bool, model: RecognitionModel, fast: Bool?,
                     minimumDuration: TimeInterval? = nil) async throws {
        guard lifecycleCommandsInFlight == 0 else { throw RecordingEngineError.alreadyRecording }
        if let minimumDuration {
            guard minimumDuration.isFinite && minimumDuration >= 0 else { throw ConfigError.invalidDuration }
            guard status == .recording else { throw RecordingEngineError.notRecording }
        }
        let device = requestedDevice ?? currentDevice
        let preview = fast ?? lowLatencyTranscription
        if currentSession == nil && (status == .idle || status == .unsupported || status == .error) {
            let previous = lowLatencyTranscription
            lowLatencyTranscription = preview
            do {
                try await start(locale: requested ?? .current, device: device, systemAudio: systemAudio, model: model)
            } catch {
                lowLatencyTranscription = previous
                throw error
            }
            return
        }

        guard status == .recording, let session = currentSession,
              let mic = recognitionFeeds[.microphone] else { throw RecordingEngineError.notRecording }
        lifecycleCommandsInFlight += 1
        defer { lifecycleCommandsInFlight -= 1 }
        let factory = try factory(for: model)
        let generation = lifecycleGeneration
        let system = recognitionFeeds[.systemAudio]
        let locale = requested ?? currentLocale
        let languageChanged = locale.identifier(.bcp47) != currentLocale.identifier(.bcp47)
        let changeRecognition = languageChanged || model != recognitionModel || preview != lowLatencyTranscription
        let changeMic = device != currentDevice
        let changeSystem = systemAudio != isSystemAudioEnabled
        guard changeRecognition || changeMic || changeSystem else {
            if let minimumDuration { try saveMinimumDuration(minimumDuration) }
            return
        }

        func checkSession() throws {
            guard lifecycleGeneration == generation, status == .recording, currentSession?.id == session.id,
                  !pauseInProgress, !isStopping, lifecycleCommandsInFlight == 1,
                  micRestartTask == nil, sysRestartTask == nil,
                  recognitionFeeds[.microphone] === mic, recognitionFeeds[.systemAudio] === system
            else { throw RecordingEngineError.notRecording }
        }
        if languageChanged || model != recognitionModel {
            try await ensureTranscriptionAvailable(locale: locale, switchingTo: model)
            try checkSession()
        }

        var newMic: (buffers: AsyncStream<AVAudioPCMBuffer>, format: AVAudioFormat,
                     stop: @Sendable () async -> Void)?
        var newSystem: AudioSource?
        var newSystemInput: (buffers: AsyncStream<AVAudioPCMBuffer>, format: AVAudioFormat)?
        // A newly opened device buffers PCM during the outgoing recognizer's
        // drain. Anchor its track when capture begins, before the drain.
        var micAnchor = Date()
        var systemAnchor = Date()
        var nextMic: SpeechRecognizerHandle?
        var nextSystem: SpeechRecognizerHandle?
        do {
            if changeMic {
                newMic = try await audioSourceFactory.makeMicrophoneSource(device: device)
                micAnchor = Date()
                try checkSession()
            }
            if changeMic || changeRecognition {
                nextMic = try await factory.makeRecognizer(locale: locale, format: newMic?.format ?? mic.format,
                                                          source: .microphone, fastResults: preview)
                try checkSession()
            }
            if systemAudio && changeSystem {
                let source = audioSourceFactory.makeSystemAudioSource()
                newSystem = source
                do {
                    newSystemInput = try await source.start()
                    systemAnchor = Date()
                } catch SystemAudioError.noDisplaysAvailable {
                    // Keep the user's selection armed until a display returns.
                    newSystem = nil
                }
                try checkSession()
            }
            if systemAudio && (changeSystem || changeRecognition), let format = newSystemInput?.format ?? system?.format {
                nextSystem = try await factory.makeRecognizer(locale: locale, format: format,
                                                             source: .systemAudio, fastResults: preview)
                try checkSession()
            }

            // Stop, pause and sleep wait only for the actual cutover. They can
            // interrupt a model download without waiting for it to complete.
            if nextMic != nil { switchingSources.insert(.microphone) }
            if changeSystem || nextSystem != nil { switchingSources.insert(.systemAudio) }
            if languageChanged {
                try await repository.updateSessionLocale(session.id, locale: locale)
            }
            if let minimumDuration {
                do {
                    try saveMinimumDuration(minimumDuration) { settings in
                        settings.lastLocale = locale.identifier(.bcp47)
                        settings.lowLatencyTranscription = preview
                        settings.lastDevice = device
                        settings.lastSystemAudioEnabled = systemAudio
                    }
                } catch {
                    if languageChanged {
                        try await repository.updateSessionLocale(session.id, locale: currentLocale)
                    }
                    throw error
                }
            }
        } catch {
            await newMic?.stop()
            await newSystem?.stop()
            finishSwitch()
            throw error
        }

        // Rotate both inputs before awaiting either tail. No buffered audio
        // from the previous recognizer is replayed to the new backend.
        let micInput = nextMic != nil && !changeMic ? mic.nextInput() : nil
        let sysInput = nextSystem != nil && !changeSystem ? system?.nextInput() : nil
        if changeSystem && !systemAudio {
            sysParkedAwaitingDisplay = false
            (systemAudioSource as? SystemAudioSource)?.recoveryDelegate = nil
            await systemAudioSource?.stop()
            await drainCapture(.systemAudio)
            systemAudioSource = nil
            pendingSystemLevel = 0
        }
        if changeMic {
            await micStopClosure?()
            await drainCapture(.microphone)
        }
        if switchingSources.contains(.microphone) {
            await micRecognizerHandle?.stop()
            await recognizerTask?.value
            await emit(.partialText("", .microphone))
        }
        if switchingSources.contains(.systemAudio) {
            await sysRecognizerHandle?.stop()
            await systemRecognizerTask?.value
            sysRecognizerHandle = nil
            systemRecognizerTask = nil
            await emit(.partialText("", .systemAudio))
        }

        let priorMicDuration = newMic == nil ? 0 : await microphoneSpeakers.ring.latestTime()
        let priorSysDuration = newSystem == nil ? 0 : await systemSpeakers.ring.latestTime()
        if let newMic {
            micStopClosure = newMic.stop
            lastMicFormat = newMic.format
            lastDeviceUID = captureDeviceUID(observed: deviceUIDProvider())
            micSilenceWatchdog.reset()
        }
        if changeSystem {
            sysRecovery = SourceRecovery()
        }
        if let newSystem {
            systemAudioSource = newSystem
            (newSystem as? SystemAudioSource)?.recoveryDelegate = self
        }

        currentSession?.locale = locale
        currentLocale = locale
        currentDevice = device
        recognitionModel = model
        lowLatencyTranscription = preview
        lastUsedDevice = device
        isSystemAudioEnabled = systemAudio
        lastUsedSystemAudio = systemAudio
        finishSwitch()

        if let nextMic {
            if let newMic {
                attach(nextMic, to: .microphone,
                       buffers: tappedStream(newMic.buffers, format: newMic.format,
                                             isMic: true, priorDuration: priorMicDuration, anchor: micAnchor))
            } else if let micInput {
                attach(nextMic, to: .microphone, buffers: micInput.stream, offset: micInput.offset)
            }
        }
        if let nextSystem {
            if let newSystemInput {
                attach(nextSystem, to: .systemAudio,
                       buffers: tappedStream(newSystemInput.buffers, format: newSystemInput.format,
                                             isMic: false, priorDuration: priorSysDuration, anchor: systemAnchor))
            } else if let sysInput {
                attach(nextSystem, to: .systemAudio, buffers: sysInput.stream, offset: sysInput.offset)
            }
        }
        if changeSystem && !systemAudio {
            scheduleDedupTrigger(sessionId: session.id)
        } else if changeSystem && newSystem == nil {
            await parkSystemPipelineUntilDisplay(reason: "reconfigure:noDisplaysAvailable")
        }
        if minimumDuration == nil {
            await persistLastKnownAudioConfig(device: device, systemAudio: systemAudio)
        }
    }

    func waitForSwitch() async {
        while !switchingSources.isEmpty || splitWaiters != nil {
            if !switchingSources.isEmpty {
                await withCheckedContinuation { switchWaiters.append($0) }
            } else {
                await waitForSplit()
            }
        }
    }

    private func finishSwitch() {
        switchingSources.removeAll()
        for waiter in switchWaiters { waiter.resume() }
        switchWaiters.removeAll()
    }

    /// Best-effort settings persistence after a successful start. Failure
    /// is non-fatal: we emit a transient error event and continue. The
    /// recording session is unaffected — settings persistence is a
    /// next-launch convenience, not a runtime requirement.
    ///
    /// No store means no persistence (#116). Only `RunCommand` hands the
    /// engine a `FileSettingsStore`; tests construct engines without one
    /// and so cannot reach the user's settings file at all.
    func persistLastKnownAudioConfig(device: String?, systemAudio: Bool) async {
        guard let settingsStore else { return }

        var settings: PearSettings
        do {
            settings = try settingsStore.load()
        } catch {
            // The file exists but could not be read. Writing here would
            // mean writing defaults over settings the user still has, so
            // report it and leave the file alone.
            await emit(.error(
                "Skipped saving last-known audio config: could not read settings: \(error)",
                isTransient: true
            ))
            return
        }

        settings.lastLocale = currentLocale.identifier(.bcp47)
        settings.lowLatencyTranscription = lowLatencyTranscription
        settings.lastDevice = device
        settings.lastSystemAudioEnabled = systemAudio
        do {
            try settingsStore.save(settings)
        } catch {
            await emit(.error("Failed to save last-known audio config: \(error)", isTransient: true))
        }
    }
}
