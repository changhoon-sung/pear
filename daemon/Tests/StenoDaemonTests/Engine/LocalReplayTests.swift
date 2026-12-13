import AVFoundation
import Foundation
import GRDB
import Testing
@testable import StenoDaemon

/// Optional on-device smoke test. Feed a 16 kHz mono speech fixture at capture
/// speed through the real analyzer without touching a microphone or daemon.
struct LocalReplayTests {
    @Test(.enabled(if: ProcessInfo.processInfo.environment["PEAR_REPLAY_AUDIO"] != nil))
    @MainActor func localReplay() async throws {
        let path = try #require(ProcessInfo.processInfo.environment["PEAR_REPLAY_AUDIO"])
        let file = try AVAudioFile(forReading: URL(fileURLWithPath: path))
        let sources = MockAudioSourceFactory()
        try #require(file.processingFormat == sources.micFormat)
        let queue: DatabaseQueue
        if let dir = ProcessInfo.processInfo.environment["PEAR_REPLAY_DIRECTORY"] {
            let fixture = URL(fileURLWithPath: dir).appendingPathComponent("replay-\(UUID()).sqlite")
            queue = try DatabaseConfiguration.makeQueue(at: fixture)
        } else {
            queue = try DatabaseConfiguration.makeInMemoryQueue()
        }
        let delegate = MockRecordingEngineDelegate()
        let engine = RecordingEngine(
            repository: SQLiteTranscriptRepository(dbQueue: queue),
            permissionService: MockPermissionService(),
            audioSourceFactory: sources,
            speechRecognizerFactory: DefaultSpeechRecognizerFactory(),
            delegate: delegate, archive: AudioArchive(queue: queue),
            lowLatencyTranscription: true)
        let locale = ProcessInfo.processInfo.environment["PEAR_REPLAY_LOCALE"] ?? "en-US"
        _ = try await engine.start(locale: Locale(identifier: locale))
        let clock = ContinuousClock()
        var next = clock.now
        var silence = 30
        while file.framePosition < file.length || silence > 0 {
            let buffer = try #require(AVAudioPCMBuffer(pcmFormat: sources.micFormat, frameCapacity: 1280))
            if file.framePosition < file.length {
                try file.read(into: buffer)
            } else {
                buffer.frameLength = 1280
                let data = try #require(buffer.floatChannelData)
                data[0].update(repeating: 0, count: 1280)
                silence -= 1
            }
            next += .seconds(Double(buffer.frameLength) / 16000)
            try await clock.sleep(until: next)
            sources.emitMicBuffer(buffer)
        }
        let previews = await delegate.partialTexts
        await engine.stop()
        let finals = await delegate.finalizedSegments
        #expect(previews.contains { !$0.0.isEmpty })
        #expect(!finals.isEmpty)
        let feed = try await queue.read { db in
            try String.fetchAll(db, sql: """
                SELECT s.text FROM transcript_feed f JOIN segments s ON s.id=f.segment_id ORDER BY f.cursor
                """)
        }
        #expect(feed == finals.map(\.text))
        for segment in finals {
            if let start = segment.audioStart, let end = segment.audioEnd {
                let lag = segment.createdAt.timeIntervalSince(segment.capturedAt) - (end - start)
                print("Replay estimate from audio end to segment creation: \(Int(lag * 1000)) ms")
            }
            let clips = try await AudioArchive(queue: queue).clips(for: segment.id)
            #expect(!clips.isEmpty)
        }
    }
}
