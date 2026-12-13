import Testing
import Foundation
@testable import StenoDaemon

@Suite("CommandDispatcher Tests")
struct CommandDispatcherTests {

    @MainActor
    private func makeDispatcher() -> (
        dispatcher: CommandDispatcher,
        engine: RecordingEngine,
        broadcaster: EventBroadcaster
    ) {
        let repo = MockTranscriptRepository()
        let summarizer = MockSummarizationService()
        let coordinator = RollingSummaryCoordinator(
            repository: repo,
            summarizer: summarizer,
            triggerCount: 100,
            timeThreshold: 3600
        )

        let engine = RecordingEngine(
            repository: repo,
            permissionService: MockPermissionService(),
            summaryCoordinator: coordinator,
            audioSourceFactory: MockAudioSourceFactory(),
            speechRecognizerFactory: MockSpeechRecognizerFactory()
        )

        let broadcaster = EventBroadcaster()
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: broadcaster)

        return (dispatcher, engine, broadcaster)
    }

    @Test @MainActor func startCommandStartsEngine() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()

        let command = DaemonCommand(cmd: "start", locale: "en_US")
        await dispatcher.handle(command, from: client)

        let status = await engine.status
        #expect(status == .recording)

        // Response should have sessionId
        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].sessionId != nil)
        #expect(responses[0].recording == true)

        await engine.stop()
    }

    @Test @MainActor func stopCommandStopsEngine() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()

        // Start first
        _ = try await engine.start()

        let command = DaemonCommand(cmd: "stop")
        await dispatcher.handle(command, from: client)

        let status = await engine.status
        #expect(status == .idle)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].recording == false)
    }

    @Test @MainActor func statusCommandReturnsState() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()

        let command = DaemonCommand(cmd: "status")
        await dispatcher.handle(command, from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].status == "idle")
        #expect(responses[0].recording == false)
    }

    @Test @MainActor func devicesCommandReturnsList() async throws {
        let (dispatcher, _, _) = makeDispatcher()
        let client = MockClientConnection()

        let command = DaemonCommand(cmd: "devices")
        await dispatcher.handle(command, from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].devices != nil)
    }

    @Test @MainActor func subscribeCommandSubscribesClient() async throws {
        let (dispatcher, _, broadcaster) = makeDispatcher()
        let client = MockClientConnection()

        let command = DaemonCommand(cmd: "subscribe", events: ["partial", "segment"])
        await dispatcher.handle(command, from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)

        // Verify subscription works by sending an event through broadcaster
        let engine = await makeMinimalEngine()
        await broadcaster.engine(engine, didEmit: .partialText("test", .microphone))

        let events = await client.sentEvents
        #expect(events.count == 1)
    }

    // MARK: - #86 subscribe response ordering

    @Test @MainActor func subscribeResponsePrecedesReplayedEvents() async throws {
        // A client reads the socket line by line, so the response to
        // `subscribe` must be the FIRST line written on that connection.
        // #62's replay-on-subscribe wrote model readiness from inside the
        // handler, i.e. before the dispatcher wrote the response — the
        // client then decoded a `model_status` event as its response, saw no
        // `ok` field, and reported "subscribe not ok" with an empty error.
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()

        // Starting the engine makes it report model readiness, which is the
        // precondition for the replay firing on the next subscribe.
        await dispatcher.handle(DaemonCommand(cmd: "start", locale: "en_US"), from: client)
        await client.reset()

        await dispatcher.handle(DaemonCommand(cmd: "subscribe"), from: client)

        let lines = await client.sentLines
        #expect(!lines.isEmpty)
        guard case .response(let response)? = lines.first else {
            Issue.record("First line on the wire was not the subscribe response: \(lines)")
            await engine.stop()
            return
        }
        #expect(response.ok == true)

        // And the replay still happens — just after the response.
        let replayed = lines.dropFirst().compactMap { line -> DaemonEvent? in
            if case .event(let event) = line { return event }
            return nil
        }
        #expect(replayed.contains { $0.event == "model_status" })

        await engine.stop()
    }

    @Test @MainActor func subscribeResponsePrecedesBroadcastEvents() async throws {
        // The general form of the same bug: registering the client with the
        // broadcaster opens the event firehose on its connection. While
        // recording, level events alone fire at 10Hz, so anything written
        // between registration and the response can beat it. Nothing may be
        // written to the client between the two.
        let (dispatcher, engine, broadcaster) = makeDispatcher()
        let client = MockClientConnection()

        await dispatcher.handle(DaemonCommand(cmd: "subscribe"), from: client)

        let lines = await client.sentLines
        guard case .response? = lines.first else {
            Issue.record("First line on the wire was not the subscribe response: \(lines)")
            return
        }

        // Subscription is live: events broadcast after the response arrive.
        await broadcaster.engine(engine, didEmit: .partialText("test", .microphone))
        let after = await client.sentLines
        let events = after.dropFirst().compactMap { line -> DaemonEvent? in
            if case .event(let event) = line { return event }
            return nil
        }
        #expect(events.contains { $0.event == "partial" })
    }

    @Test @MainActor func reconfigureWithoutSystemAudioReturnsError() async throws {
        let (dispatcher, _, _) = makeDispatcher()
        let client = MockClientConnection()

        let command = DaemonCommand(cmd: "reconfigure")
        await dispatcher.handle(command, from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == false)
        #expect(responses[0].error?.contains("systemAudio") == true)
    }

    @Test @MainActor func reconfigureStartsRecordingWithNewSystemAudio() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()

        let command = DaemonCommand(cmd: "reconfigure", systemAudio: true)
        await dispatcher.handle(command, from: client)

        let status = await engine.status
        #expect(status == .recording)
        let systemAudio = await engine.isSystemAudioEnabled
        #expect(systemAudio == true)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].recording == true)
        #expect(responses[0].systemAudio == true)
        #expect(responses[0].sessionId != nil)

        await engine.stop()
    }

    @Test @MainActor func reconfigureFromRecordingFlipsSystemAudio() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()

        // Start with systemAudio off.
        let original = try await engine.start(systemAudio: false)
        #expect(await engine.isSystemAudioEnabled == false)

        let command = DaemonCommand(cmd: "reconfigure", systemAudio: true)
        await dispatcher.handle(command, from: client)

        #expect(await engine.status == .recording)
        #expect(await engine.isSystemAudioEnabled == true)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].systemAudio == true)
        #expect(responses[0].sessionId == original.id.uuidString)
        await dispatcher.handle(DaemonCommand(cmd: "reconfigure", systemAudio: false), from: client)
        #expect(await engine.currentSession?.id == original.id)
        #expect(await engine.isSystemAudioEnabled == false)

        await engine.stop()
    }

    @Test @MainActor func unknownCommandReturnsError() async throws {
        let (dispatcher, _, _) = makeDispatcher()
        let client = MockClientConnection()

        let command = DaemonCommand(cmd: "unknown")
        await dispatcher.handle(command, from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == false)
        #expect(responses[0].error?.contains("Unknown command") == true)
    }

    @Test @MainActor func statusReportsHealthPulseAutomaticSetting() async throws {
        let (_, engine, broadcaster) = makeDispatcher()

        for enabled in [false, true] {
            let dispatcher = CommandDispatcher(
                engine: engine,
                broadcaster: broadcaster,
                healthPulseAutomaticEnabled: enabled
            )
            let client = MockClientConnection()

            await dispatcher.handle(DaemonCommand(cmd: "status"), from: client)

            let responses = await client.sentResponses
            #expect(responses.count == 1)
            #expect(responses[0].healthPulseAutomatic == enabled)
        }
    }

    @Test @MainActor func healthPulseCommandReturnsStructuredReport() async throws {
        let (_, engine, broadcaster) = makeDispatcher()
        let runner = DispatcherScriptedHealthPulseRunner(result: HealthPulseRunResult(
            state: .passed,
            expectedText: "Pear health pulse token amber bravo cedar delta",
            observedText: "pear health pulse token amber bravo cedar delta",
            similarity: 1,
            threshold: 0.82,
            message: "passed"
        ))
        let coordinator = HealthPulseCoordinator(
            runner: runner,
            recoverer: DispatcherNoopHealthPulseRecoverer(),
            logger: { _ in }
        )
        let dispatcher = CommandDispatcher(
            engine: engine,
            broadcaster: broadcaster,
            healthPulseCoordinator: coordinator
        )
        let client = MockClientConnection()

        await dispatcher.handle(DaemonCommand(cmd: "health_pulse"), from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].healthPulseOk == true)
        #expect(responses[0].healthPulseTrigger == "manual")
        #expect(responses[0].healthPulseState == "passed")
        #expect(responses[0].healthPulseObserved == "pear health pulse token amber bravo cedar delta")
        #expect(responses[0].healthPulseSimilarity == 1)
        #expect(responses[0].healthPulseThreshold == 0.82)
    }

    // MARK: - Cluster-4 review fixes (PR #37)

    @Test @MainActor func demarcateResponseReflectsEngineStatusOnHappyPath() async throws {
        // Copilot finding: handleDemarcate previously hardcoded
        // `recording: true / status: "recording"`. After the fix it
        // reads engine.status post-demarcate. The happy path (start
        // → demarcate while recording) MUST still surface
        // `recording: true` and `status: "recording"`.
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()

        _ = try await engine.start()

        await dispatcher.handle(DaemonCommand(cmd: "demarcate"), from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        #expect(responses[0].sessionId != nil)
        #expect(responses[0].recording == true)
        #expect(responses[0].status == "recording")

        await engine.stop()
    }

    @Test @MainActor func demarcateResponseReflectsRecoveringStatus() async throws {
        // Copilot finding: handleDemarcate must not lie about the
        // engine state when demarcate succeeds via the queued path
        // (status == .recovering). Reading engine.status after the
        // call surfaces the truth.
        //
        // Drive into `.recovering` by failing the recognizer + stalling
        // the backoff loop, then call demarcate via the dispatcher.
        let repo = MockTranscriptRepository()
        let perms = MockPermissionService()
        let summarizer = MockSummarizationService()
        let af = MockAudioSourceFactory()
        let rf = MockSpeechRecognizerFactory()
        rf.handle.errorToThrow = SpeechRecognitionError.recognitionFailed("test failure")
        let del = MockRecordingEngineDelegate()

        let coordinator = RollingSummaryCoordinator(
            repository: repo,
            summarizer: summarizer,
            triggerCount: 100,
            timeThreshold: 3600
        )
        let engine = RecordingEngine(
            repository: repo,
            permissionService: perms,
            summaryCoordinator: coordinator,
            audioSourceFactory: af,
            speechRecognizerFactory: rf,
            delegate: del,
            backoffSleep: { _ in try await Task.sleep(for: .seconds(60)) },
            emptySessionMinChars: 0,
            emptySessionMinDurationSeconds: 0,
            retentionDays: 0
        )
        let broadcaster = EventBroadcaster()
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: broadcaster)
        let client = MockClientConnection()

        _ = try await engine.start()

        // Wait for .recovering.
        let deadline = Date().addingTimeInterval(1.0)
        while Date() < deadline {
            if await engine.status == .recovering { break }
            try await Task.sleep(for: .milliseconds(20))
        }
        #expect(await engine.status == .recovering)

        await dispatcher.handle(DaemonCommand(cmd: "demarcate"), from: client)

        let responses = await client.sentResponses
        #expect(responses.count == 1)
        #expect(responses[0].ok == true)
        // The fix: status reflects engine.status truthfully.
        #expect(responses[0].status == "recovering")
        #expect(responses[0].recording == false)
    }

    // MARK: - Helper

    @MainActor
    private func makeMinimalEngine() -> RecordingEngine {
        RecordingEngine(
            repository: MockTranscriptRepository(),
            permissionService: MockPermissionService(),
            summaryCoordinator: RollingSummaryCoordinator(
                repository: MockTranscriptRepository(),
                summarizer: MockSummarizationService()
            ),
            audioSourceFactory: MockAudioSourceFactory(),
            speechRecognizerFactory: MockSpeechRecognizerFactory()
        )
    }
    @Test @MainActor func reconfigureChangesLanguageAndReportsIt() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        _ = try await engine.start(locale: Locale(identifier: "en-US"), systemAudio: true)
        let before = await engine.currentSession?.id
        let client = MockClientConnection()
        await dispatcher.handle(DaemonCommand(cmd: "reconfigure", locale: "ko-KR", systemAudio: true), from: client)
        let response = try #require(await client.sentResponses.first)
        #expect(response.ok)
        #expect(response.locale == "ko-KR")
        #expect(response.recording == true)
        #expect(response.systemAudio == true)
        #expect(await engine.currentSession?.locale.identifier(.bcp47) == "ko-KR")
        #expect(await engine.currentSession?.id == before)
        await client.reset()
        await dispatcher.handle(DaemonCommand(cmd: "status"), from: client)
        #expect(await client.sentResponses.first?.locale == "ko-KR")
        await engine.stop()
    }

    @Test @MainActor func reconfigureDoesNotResumePausedRecording() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        _ = try await engine.start(locale: Locale(identifier: "en-US"))
        let client = MockClientConnection()
        await dispatcher.handle(DaemonCommand(cmd: "pause", indefinite: true), from: client)
        await client.reset()
        await dispatcher.handle(DaemonCommand(cmd: "reconfigure", locale: "ko-KR", systemAudio: false), from: client)
        #expect(await client.sentResponses.first?.ok == false)
        #expect(await engine.status == .paused)
        #expect(await engine.currentLocale.identifier(.bcp47) == "en-US")
        await engine.stop()
    }

    @Test @MainActor func fastModeSwitchesBothWaysAndReachesRecognizer() async throws {
        let repo = MockTranscriptRepository()
        let factory = MockSpeechRecognizerFactory()
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: factory)
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: EventBroadcaster())
        let client = MockClientConnection()
        let session = try await engine.start(locale: Locale(identifier: "ko-KR"))
        for enabled in [true, false] {
            await client.reset()
            await dispatcher.handle(DaemonCommand(cmd: "reconfigure", systemAudio: false, lowLatencyTranscription: enabled), from: client)
            let response = try #require(await client.sentResponses.first)
            #expect(response.ok)
            #expect(response.lowLatencyTranscription == enabled)
            #expect(response.sessionId == session.id.uuidString)
            #expect(response.locale == "ko-KR")
            #expect(factory.lastFastResults == enabled)
            #expect(await engine.lowLatencyTranscription == enabled)
        }
        await engine.stop()
    }

    @Test @MainActor func pausedFastModeOnlyChangesPreference() async throws {
        let (dispatcher, engine, _) = makeDispatcher()
        let client = MockClientConnection()
        _ = try await engine.start()
        await dispatcher.handle(DaemonCommand(cmd: "pause", indefinite: true), from: client)
        await client.reset()
        await dispatcher.handle(DaemonCommand(cmd: "reconfigure", systemAudio: false, lowLatencyTranscription: true), from: client)
        #expect(await client.sentResponses.first?.ok == true)
        #expect(await engine.status == .paused)
        #expect(await engine.lowLatencyTranscription == true)
        #expect(await client.sentResponses.first?.pausedIndefinitely == true)
        #expect(await client.sentResponses.first?.recording == false)
        await engine.stop()
    }

    @Test @MainActor func failedFastModeSwitchRestoresPreviousMode() async throws {
        struct Failure: Error {}
        let repo = MockTranscriptRepository()
        let factory = MockSpeechRecognizerFactory()
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: factory)
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: EventBroadcaster())
        let session = try await engine.start()
        factory.factoryError = Failure()
        let client = MockClientConnection()
        await dispatcher.handle(DaemonCommand(cmd: "reconfigure", systemAudio: false, lowLatencyTranscription: true), from: client)
        #expect(await client.sentResponses.first?.ok == false)
        #expect(await engine.lowLatencyTranscription == false)
        #expect(await engine.currentSession?.id == session.id)
        #expect(await engine.status == .recording)
        #expect(!factory.micHandle.stopCalled)
        await engine.stop()
    }

    @Test @MainActor func startupRestoresFastModeToRecognizerAndStatus() async throws {
        let repo = MockTranscriptRepository()
        let factory = MockSpeechRecognizerFactory()
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: factory,
            lowLatencyTranscription: true)
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: EventBroadcaster())
        _ = try await engine.start()
        #expect(factory.lastFastResults)
        let client = MockClientConnection()
        await dispatcher.handle(DaemonCommand(cmd: "status"), from: client)
        #expect(await client.sentResponses.first?.lowLatencyTranscription == true)
        await engine.stop()
    }

}

private actor DispatcherScriptedHealthPulseRunner: HealthPulseRunning {
    private let result: HealthPulseRunResult

    init(result: HealthPulseRunResult) {
        self.result = result
    }

    func run(trigger: HealthPulseTrigger) async -> HealthPulseRunResult {
        result
    }
}

private struct DispatcherNoopHealthPulseRecoverer: HealthPulseRecovering {
    func recover(step: HealthPulseRecoveryStep, trigger: HealthPulseTrigger) async -> HealthPulseRecoveryAttempt {
        HealthPulseRecoveryAttempt(step: step, ok: true, message: "noop")
    }
}

extension CommandDispatcherTests {
    @Test @MainActor func cloudIsExplicitEvenWithCredentials() async throws {
        let local = MockSpeechRecognizerFactory()
        let cloud = MockSpeechRecognizerFactory()
        let engine = RecordingEngine(repository: MockTranscriptRepository(),
            permissionService: MockPermissionService(), audioSourceFactory: MockAudioSourceFactory(),
            speechRecognizerFactory: local, cloudFactory: cloud)
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: EventBroadcaster())
        let client = MockClientConnection()
        let original = try await engine.start()
        #expect(await engine.recognitionModel == .local)
        #expect(!cloud.micHandle.stopCalled)
        await dispatcher.handle(DaemonCommand(cmd: "reconfigure", systemAudio: false,
                                               recognitionModel: "nova-3"), from: client)
        #expect(await engine.recognitionModel == .nova3)
        #expect(local.micHandle.stopCalled)
        #expect(await engine.currentSession?.id == original.id)
        try await engine.pause(autoResumeSeconds: nil)
        #expect(cloud.micHandle.stopCalled)
        #expect(await engine.recognitionModel == .local)
        try await engine.resume()
        #expect(await engine.recognitionModel == .local)
        await engine.stop()
    }

    @Test @MainActor func invalidOrUnavailableProviderLeavesLocalSessionRunning() async throws {
        let (dispatcher,engine,_) = makeDispatcher()
        let session = try await engine.start()
        for model in ["nova-3","unknown"] {
            let client = MockClientConnection()
            await dispatcher.handle(DaemonCommand(cmd:"reconfigure", systemAudio:false, recognitionModel:model), from:client)
            #expect(await client.sentResponses.first?.ok == false)
            #expect(await engine.currentSession?.id == session.id)
        }
        await engine.stop()
    }
}
