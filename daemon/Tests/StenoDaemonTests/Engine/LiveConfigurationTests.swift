import AVFoundation
import GRDB
import Testing
@testable import StenoDaemon

@MainActor
struct LiveConfigurationTests {
    private func second(_ format: AVAudioFormat) throws -> AVAudioPCMBuffer {
        let frames = AVAudioFrameCount(format.sampleRate)
        let buffer = try #require(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: frames))
        buffer.frameLength = frames
        buffer.floatChannelData?[0].update(repeating: 0.25, count: Int(frames))
        return buffer
    }

    @Test func audioAndFinalsStayTogetherAcrossSwitches() async throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        let repo = SQLiteTranscriptRepository(dbQueue: queue)
        let sources = MockAudioSourceFactory()
        let factory = MockSpeechRecognizerFactory()
        let firstMic = MockSpeechRecognizerHandle()
        firstMic.finalOnStop = RecognizerResult(text: "before", isFinal: true,
                                               audioStartSeconds: 0, audioDurationSeconds: 0.5)
        factory.enqueueMicHandle(firstMic)
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: sources, speechRecognizerFactory: factory, archive: AudioArchive(queue: queue))
        let session = try await engine.start(locale: Locale(identifier: "en-US"))
        sources.emitMicBuffer(try second(sources.micFormat))
        try await engine.reconfigure(locale: nil, device: nil, systemAudio: true, model: .local, fast: nil)
        #expect(!firstMic.stopCalled)
        #expect(factory.micMakeCount == 1)
        sources.systemAudioSource.emit(try second(sources.micFormat))
        // Wait until the tap has actually received the first second of mic audio.
        for _ in 0..<100 {
            if !(await engine.diarizationWindow(isMic: true, from: 0, to: 1)).isEmpty { break }
            try await Task.sleep(for: .milliseconds(5))
        }

        try await engine.reconfigure(locale: Locale(identifier: "ko-KR"), device: nil,
                                     systemAudio: true, model: .local, fast: true)
        #expect(!sources.systemAudioSource.stopCalled)
        #expect(factory.sysMakeCount == 2)
        #expect(firstMic.stopCalled)
        #expect(await engine.segmentCount == 1)
        sources.emitMicBuffer(try second(sources.micFormat))
        factory.sysHandle.finalOnStop = RecognizerResult(text: "system", isFinal: true, source: .systemAudio)
        try await engine.reconfigure(locale: nil, device: nil, systemAudio: false, model: .local, fast: nil)
        #expect(sources.systemAudioSource.stopCalled)
        #expect(!factory.micHandle.stopCalled)
        #expect(sources.micCreateCount == 1)
        #expect(await engine.segmentCount == 2)
        let active = try #require(try await repo.session(session.id))
        #expect(active.status == .active)
        #expect(active.endedAt == nil)
        #expect(active.locale.identifier(.bcp47) == "ko-KR")
        #expect(await engine.currentSession?.startedAt == session.startedAt)
        factory.micHandle.finalOnStop = RecognizerResult(text: "after", isFinal: true,
                                                        audioStartSeconds: 0.2, audioDurationSeconds: 0.5)
        await engine.stop()
        let segments = try await repo.segments(for: session.id).sorted { $0.sequenceNumber < $1.sequenceNumber }
        #expect(segments.map(\.sequenceNumber) == [1, 2, 3])
        #expect(segments.map(\.text) == ["before", "system", "after"])
        #expect(segments.last?.audioStart == 1.2)
        let rows = try await queue.read { db in
            try Row.fetchAll(db, sql: "SELECT * FROM audio_chunks ORDER BY source").map {
                ($0["session_id"] as String, $0["source"] as String, $0["duration"] as Double)
            }
        }
        #expect(rows.map { $0.0 } == [session.id.uuidString, session.id.uuidString])
        #expect(rows.map { $0.1 } == ["microphone", "systemAudio"])
        #expect(rows.map { $0.2 } == [2, 1])
    }

    @Test func changingBackendsAndInputsKeepsTheSameCaptureAndPreferences() async throws {
        let sources = MockAudioSourceFactory()
        let local = MockSpeechRecognizerFactory()
        let cloud = MockSpeechRecognizerFactory()
        let settings = MockSettingsStore()
        let engine = RecordingEngine(repository: MockTranscriptRepository(), permissionService: MockPermissionService(),
            audioSourceFactory: sources, speechRecognizerFactory: local, cloudFactory: cloud, settingsStore: settings)
        let session = try await engine.start(locale: Locale(identifier: "en-US"), device: "first", systemAudio: true)
        try await engine.reconfigure(locale: nil, device: nil, systemAudio: true, model: .nova3, fast: nil)
        #expect(local.micHandle.stopCalled && local.sysHandle.stopCalled)
        #expect(cloud.micMakeCount == 1 && cloud.sysMakeCount == 1)
        #expect(!sources.systemAudioSource.stopCalled)
        try await engine.reconfigure(locale: Locale(identifier: "ko-KR"), device: nil,
                                     systemAudio: false, model: .local, fast: true)
        #expect(cloud.micHandle.stopCalled && cloud.sysHandle.stopCalled)
        #expect(sources.micCreateCount == 1)
        #expect(sources.systemAudioSource.stopCalled)
        #expect(await engine.currentSession?.id == session.id)
        #expect(settings.stored.lastLocale == "ko-KR")
        #expect(settings.stored.lastDevice == "first")
        #expect(settings.stored.lastSystemAudioEnabled == false)
        #expect(settings.stored.lowLatencyTranscription)
        try await engine.reconfigure(locale: nil, device: "second", systemAudio: true, model: .local, fast: nil)
        #expect(await engine.currentSession?.id == session.id)
        #expect(sources.liveMicSources == 1)
        #expect(settings.stored.lastDevice == "second")
        #expect(settings.stored.lastSystemAudioEnabled == true)
        await engine.stop()
        #expect(sources.liveMicSources == 0)
    }

    @Test func parkedSystemInputFollowsSelectionWithoutRestartingMic() async throws {
        let sources = MockAudioSourceFactory()
        let engine = RecordingEngine(repository: MockTranscriptRepository(), permissionService: MockPermissionService(),
            audioSourceFactory: sources, speechRecognizerFactory: MockSpeechRecognizerFactory())
        let session = try await engine.start()
        sources.systemAudioSource.errorToThrow = SystemAudioError.noDisplaysAvailable
        try await engine.reconfigure(locale: nil, device: nil, systemAudio: true, model: .local, fast: nil)
        #expect(await engine.isSystemAudioEnabled)
        sources.systemAudioSource.reset()
        await engine.handleDisplayBecameAvailable()
        #expect(sources.systemAudioSource.startCalled)
        try await engine.reconfigure(locale: nil, device: nil, systemAudio: false, model: .local, fast: nil)
        #expect(sources.systemAudioSource.stopCalled)
        #expect(sources.micCreateCount == 1)
        #expect(await engine.currentSession?.id == session.id)
        await engine.stop()
    }

    @Test func failedInputChangeLeavesAllOtherChoicesLive() async throws {
        let sources = MockAudioSourceFactory()
        let factory = MockSpeechRecognizerFactory()
        let engine = RecordingEngine(repository: MockTranscriptRepository(), permissionService: MockPermissionService(),
            audioSourceFactory: sources, speechRecognizerFactory: factory)
        let session = try await engine.start(locale: Locale(identifier: "en-US"))
        sources.systemAudioSource.errorToThrow = MockAudioSourceFactory.InjectedError()
        await #expect(throws: MockAudioSourceFactory.InjectedError.self) {
            try await engine.reconfigure(locale: Locale(identifier: "ko-KR"), device: nil,
                                         systemAudio: true, model: .local, fast: true)
        }
        #expect(await engine.currentSession == session)
        #expect(await engine.isSystemAudioEnabled == false)
        #expect(await engine.lowLatencyTranscription == false)
        #expect(await engine.status == .recording)
        #expect(!factory.micHandle.stopCalled)
        await engine.stop()
    }

    @Test func pauseDuringModelPreparationCannotReopenCapture() async throws {
        struct Gate: TranscriptionModelGate {
            let wait = AsyncGate()
            func prepare(locale: Locale) async -> TranscriptionGateOutcome {
                if locale.identifier.hasPrefix("ko") { await wait.wait() }
                return .ready
            }
        }
        let gate = Gate()
        let sources = MockAudioSourceFactory()
        let engine = RecordingEngine(repository: MockTranscriptRepository(), permissionService: MockPermissionService(),
            audioSourceFactory: sources, speechRecognizerFactory: MockSpeechRecognizerFactory(), transcriptionGate: gate)
        try await engine.start(locale: Locale(identifier: "en-US"))
        let pending = Task {
            try await engine.reconfigure(locale: Locale(identifier: "ko-KR"), device: nil,
                                         systemAudio: true, model: .local, fast: true)
        }
        defer { gate.wait.open() }
        for _ in 0..<100 where gate.wait.arrivals == 0 { try await Task.sleep(for: .milliseconds(5)) }
        try #require(gate.wait.arrivals == 1)
        try await engine.pause(autoResumeSeconds: nil)
        gate.wait.open()
        await #expect(throws: RecordingEngineError.notRecording) { try await pending.value }
        #expect(await engine.status == .paused)
        #expect(sources.liveMicSources == 0)
        #expect(!sources.systemSourceCreated)
        await engine.stop()
    }

    @Test func feedSeparatesAudioAcrossBackendsWhileTheOldStreamDrains() async throws {
        let format = MockAudioSourceFactory().micFormat
        let feed = RecognitionFeed(format: format, policy: .unbounded)
        let first = feed.nextInput()
        _ = feed.send(try second(format))
        let next = feed.nextInput()
        let short = try second(format)
        short.frameLength = 4000
        _ = feed.send(short)
        feed.finish()

        var oldFrames: [AVAudioFrameCount] = []
        var newFrames: [AVAudioFrameCount] = []
        for await buffer in first.stream { oldFrames.append(buffer.frameLength) }
        for await buffer in next.stream { newFrames.append(buffer.frameLength) }
        #expect(oldFrames == [16000])
        #expect(newFrames == [4000])
        #expect(next.offset == 1)
    }
}
