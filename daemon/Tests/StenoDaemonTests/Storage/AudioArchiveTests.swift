import AVFoundation
import Foundation
import GRDB
import Testing
@testable import StenoDaemon

struct AudioArchiveTests {
    @Test func archiveDefaults() throws {
        let settings = try JSONDecoder().decode(StenoSettings.self, from: Data("{}".utf8))
        #expect(settings.lowLatencyTranscription)
        #expect(settings.retentionDays == 0)
        #expect(settings.emptySessionMinDurationSeconds == 0)
        #expect(settings.emptySessionMinChars == 0)
    }

    @Test @MainActor func stopDrainsBothTracksEvenWithoutSpeech() async throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        let sources = MockAudioSourceFactory()
        let engine = RecordingEngine(
            repository: SQLiteTranscriptRepository(dbQueue: queue),
            permissionService: MockPermissionService(),
            audioSourceFactory: sources,
            speechRecognizerFactory: MockSpeechRecognizerFactory(),
            archive: AudioArchive(queue: queue)
        )
        let session = try await engine.start(systemAudio: true)
        for mic in [true,false] {
            let format = try #require(AVAudioFormat(standardFormatWithSampleRate: 48000, channels: mic ? 1 : 2))
            let buffer = try #require(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 48000))
            buffer.frameLength = 48000
            let data = try #require(buffer.floatChannelData)
            for frame in 0..<48000 {
                data[0][frame] = mic ? sin(Float(frame) * 0.2) : 0
                if !mic { data[1][frame] = sin(Float(frame) * 0.1) }
            }
            if mic { sources.emitMicBuffer(buffer) } else { sources.systemAudioSource.emit(buffer) }
        }
        await engine.stop()
        let tracks = try await queue.read { db in
            try Row.fetchAll(db, sql: "SELECT * FROM audio_chunks ORDER BY source").map {
                ($0["session_id"] as String, $0["source"] as String, $0["captured_at"] as Double,
                 $0["duration"] as Double, $0["audio"] as Data)
            }
        }
        #expect(tracks.map { $0.1 } == ["microphone","systemAudio"])
        for (id,_,start,duration,bytes) in tracks {
            #expect(id == session.id.uuidString)
            #expect(start >= session.startedAt.timeIntervalSince1970)
            #expect(duration == 1)
            let file = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".m4a")
            defer { try? FileManager.default.removeItem(at: file) }
            try bytes.write(to: file)
            let audio = try AVAudioFile(forReading: file)
            #expect(audio.fileFormat.channelCount == 1)
            #expect(audio.fileFormat.streamDescription.pointee.mFormatID == kAudioFormatMPEG4AAC)
            #expect(abs(Double(audio.length)/audio.fileFormat.sampleRate - 1) < 0.05)
            let decoded = try #require(AVAudioPCMBuffer(pcmFormat: audio.processingFormat, frameCapacity: 48000))
            try audio.read(into: decoded)
            #expect(RecordingEngine.monoSamples(decoded).contains { abs($0) > 0.1 })
        }
    }
}
