import AVFoundation
import Foundation
import GRDB
import Testing
@testable import StenoDaemon

struct SessionRecordingTests {
    @Test func mixedSessionFileAndCache() async throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        let archive = AudioArchive(queue: queue)
        let id = UUID()
        try await queue.write { db in
            try db.execute(sql: "INSERT INTO sessions(id,locale,startedAt,createdAt) VALUES (?,'en',100,100)",
                           arguments: [id.uuidString])
        }
        await #expect(throws: ArchiveError.noRecording) {
            try await archive.recording(session: id, directory: root)
        }
        func tone(_ source: AudioSourceType, _ start: Double, _ frequency: Double, _ rate: Double) async throws {
            let samples = (0..<Int(rate)).map { Float(sin(Double($0) * 2 * .pi * frequency / rate) * 0.4) }
            try await archive.save(.init(session: id, source: source, track: UUID(),
                                         start: start, rate: rate, samples: samples))
        }
        try await tone(.microphone, 100, 440, 48000)
        let snapshot = try await archive.recording(session: id, directory: root)
        #expect(snapshot.pathExtension == "m4a")
        try await tone(.systemAudio, 100.5, 880, 44100)
        try await tone(.microphone, 102, 440, 48000)
        try await queue.write { db in try db.execute(sql: "UPDATE sessions SET status='completed'") }
        let file = try await archive.recording(session: id, directory: root)
        let sound = try AVAudioFile(forReading: file)
        let rate = sound.processingFormat.sampleRate
        #expect(abs(Double(sound.length) / rate - 3) < 0.08)
        let buffer = try #require(AVAudioPCMBuffer(pcmFormat: sound.processingFormat,
                                                   frameCapacity: AVAudioFrameCount(sound.length)))
        try sound.read(into: buffer)
        let samples = RecordingEngine.monoSamples(buffer)
        func level(_ time: Double, _ frequency: Double) -> Double {
            let first = Int(time * rate)
            let end = min(first + Int(0.1 * rate), samples.count)
            guard end > first else { return 0 }
            var real = 0.0, imaginary = 0.0
            for index in first..<end {
                let phase = Double(index) * 2 * .pi * frequency / rate
                real += Double(samples[index]) * cos(phase)
                imaginary += Double(samples[index]) * sin(phase)
            }
            return hypot(real, imaginary) / Double(end - first)
        }
        #expect(level(0.2, 880) < 0.01)
        #expect(level(0.7, 440) > 0.04)
        #expect(level(0.7, 880) > 0.04)
        #expect(level(1.2, 880) > 0.04)
        #expect(level(1.7, 440) < 0.01)
        #expect(level(2.2, 440) > 0.04)
        let attributes = try FileManager.default.attributesOfItem(atPath: file.path)
        #expect(attributes[.posixPermissions] as? Int == 0o600)
        let again = try await archive.recording(session: id, directory: root)
        #expect(again == file)
        let reused = try FileManager.default.attributesOfItem(atPath: again.path)
        #expect(reused[.systemFileNumber] as? Int == attributes[.systemFileNumber] as? Int)
        let other = file.deletingLastPathComponent().appendingPathComponent("notes.txt")
        try Data("keep".utf8).write(to: other)
        try await archive.delete(session: id, recordingDirectory: root)
        #expect(FileManager.default.fileExists(atPath: other.path))
        #expect(!FileManager.default.fileExists(atPath: file.path))
        #expect(!FileManager.default.fileExists(atPath: snapshot.path))
    }
}
