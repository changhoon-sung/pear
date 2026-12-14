import AVFoundation
import Foundation
import GRDB

/// One independent M4A per interval. Keeping the payload in the foreign-key
/// graph makes a session deletion atomic, even across process crashes.
public struct AudioArchive: Sendable {
    let queue: DatabaseQueue
    static let chunkSeconds = 15.0

    struct Block: Sendable {
        let session: UUID
        let source: AudioSourceType
        let track: UUID
        let start: Double
        let rate: Double
        var samples: [Float] = []
        var duration: Double { Double(samples.count) / rate }
    }

    func save(_ block: Block) async throws {
        let data = try Self.encode(block)
        try await queue.write { db in
            try db.execute(sql: """
                INSERT INTO audio_chunks(session_id, source, track_id, captured_at, duration, audio)
                VALUES (?, ?, ?, ?, ?, ?)
                """, arguments: [block.session.uuidString, block.source.rawValue, block.track.uuidString,
                                 block.start, block.duration, data])
        }
    }

    private static func encode(_ block: Block) throws -> Data {
        let url = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".m4a")
        defer { try? FileManager.default.removeItem(at: url) }
        let file = try AVAudioFile(forWriting: url, settings: [
            AVFormatIDKey: kAudioFormatMPEG4AAC,
            AVSampleRateKey: block.rate,
            AVNumberOfChannelsKey: 1,
            AVEncoderBitRateKey: 48_000
        ])
        let count = AVAudioFrameCount(block.samples.count)
        guard let pcm = AVAudioPCMBuffer(pcmFormat: file.processingFormat, frameCapacity: count),
              let channel = pcm.floatChannelData?[0] else { throw CocoaError(.fileWriteUnknown) }
        pcm.frameLength = count
        block.samples.withUnsafeBufferPointer { samples in
            if let base = samples.baseAddress { channel.update(from: base, count: samples.count) }
        }
        try file.write(from: pcm)
        file.close()
        return try Data(contentsOf: url)
    }
}
