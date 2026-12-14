import Foundation
import GRDB
import Testing
@testable import PearDaemon

@MainActor
struct ConfigurationTests {
    private func send(_ json: String, to engine: RecordingEngine) async throws -> DaemonResponse {
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: EventBroadcaster())
        let client = MockClientConnection()
        let command = try JSONDecoder().decode(DaemonCommand.self, from: Data(json.utf8))
        await dispatcher.handle(command, from: client)
        return try #require(await client.sentResponses.first)
    }

    @Test func minimumPersistsWithoutSwitchingInputsOrResumingCapture() async throws {
        let store = MockSettingsStore()
        let sources = MockAudioSourceFactory()
        let cloud = MockSpeechRecognizerFactory()
        let engine = RecordingEngine(repository: MockTranscriptRepository(), permissionService: MockPermissionService(),
            audioSourceFactory: sources, speechRecognizerFactory: MockSpeechRecognizerFactory(),
            cloudFactory: cloud, settingsStore: store)
        let original = try await engine.start(locale: Locale(identifier: "ko-KR"), systemAudio: true, model: .nova3)
        let response = try await send(#"{"cmd":"reconfigure","emptySessionMinDurationSeconds":17}"#, to: engine)
        #expect(response.ok)
        #expect(response.emptySessionMinDurationSeconds == 17)
        #expect(response.sessionId == original.id.uuidString)
        #expect(response.recognitionModel == "nova-3")
        #expect(!cloud.micHandle.stopCalled && !cloud.sysHandle.stopCalled)
        #expect(store.stored.emptySessionMinDurationSeconds == 17)
        #expect(store.stored.lastLocale == "ko-KR")
        #expect(store.stored.lastSystemAudioEnabled == true)
        try await engine.pause()
        let off = try await send(#"{"cmd":"reconfigure","emptySessionMinDurationSeconds":0}"#, to: engine)
        #expect(off.ok && off.paused == true)
        #expect(off.emptySessionMinDurationSeconds == 0)
        #expect(await engine.status == .paused)
        #expect(sources.micCreateCount == 1)
        #expect(store.stored.emptySessionMinDurationSeconds == 0)
        await engine.stop()
    }

    @Test func minimumOnlyAffectsTheCurrentSessionAndFutureRecordings() async throws {
        let db = try DatabaseConfiguration.makeInMemoryQueue()
        let repo = SQLiteTranscriptRepository(dbQueue: db)
        let store = MockSettingsStore()
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: MockSpeechRecognizerFactory(),
            settingsStore: store, archive: AudioArchive(queue: db))
        let original = try await engine.start(locale: Locale(identifier: "en-US"))
        let current = try await engine.demarcate()
        let result = try await send(#"{"cmd":"reconfigure","systemAudio":true,"locale":"ko-KR","emptySessionMinDurationSeconds":30}"#, to: engine)
        #expect(result.ok && result.sessionId == current.id.uuidString)
        #expect(result.locale == "ko-KR")
        #expect(store.stored.emptySessionMinDurationSeconds == 30)
        await engine.stop()
        #expect(try await repo.session(original.id) != nil)
        #expect(try await repo.session(current.id) == nil)
    }

    @Test func fileBackedMinimumSurvivesRelaunchWithoutStartingCapture() async throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: dir) }
        let store = FileSettingsStore(url: dir.appendingPathComponent("settings.json"))
        let sources = MockAudioSourceFactory()
        func launch() throws -> RecordingEngine {
            let settings = try store.load()
            return RecordingEngine(repository: MockTranscriptRepository(), permissionService: MockPermissionService(),
                audioSourceFactory: sources, speechRecognizerFactory: MockSpeechRecognizerFactory(),
                settingsStore: store, emptySessionMinDurationSeconds: settings.emptySessionMinDurationSeconds)
        }
        let saved = try await send(#"{"cmd":"reconfigure","emptySessionMinDurationSeconds":15}"#, to: launch())
        #expect(saved.ok && saved.recording == false)
        let status = try await send(#"{"cmd":"status"}"#, to: launch())
        #expect(status.emptySessionMinDurationSeconds == 15)
        #expect(sources.micCreateCount == 0)
    }

    @Test func failureLeavesTheCurrentSessionUntouched() async throws {
        let store = MockSettingsStore()
        let local = MockSpeechRecognizerFactory()
        let repo = MockTranscriptRepository()
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: local, settingsStore: store)
        let original = try await engine.start(locale: Locale(identifier: "en-US"))
        let bad = try await send(#"{"cmd":"reconfigure","systemAudio":true,"emptySessionMinDurationSeconds":-1}"#, to: engine)
        #expect(!bad.ok)
        store.saveError = MockSettingsStore.InjectedError()
        let failed = try await send(#"{"cmd":"reconfigure","systemAudio":false,"locale":"ko-KR","emptySessionMinDurationSeconds":30}"#, to: engine)
        #expect(!failed.ok)
        #expect(await engine.currentSession == original)
        #expect(try await repo.session(original.id)?.locale == original.locale)
        #expect(!local.micHandle.stopCalled)
        #expect(await engine.emptySessionMinDurationSeconds == 0)
        #expect(await engine.isSystemAudioEnabled == false)
        await engine.stop()
    }
}
