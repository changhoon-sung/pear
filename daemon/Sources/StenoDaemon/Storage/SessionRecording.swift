import AVFoundation
import Foundation
import GRDB

extension AudioArchive {
    static var recordingDirectory: URL {
        URL.cachesDirectory.appending(path: "Pear/Recordings", directoryHint: .isDirectory)
    }

    private struct Piece: Sendable {
        let id: Int64
        let start: Double
        let duration: Double
        let source: String
    }

    /// Materialize a Finder-friendly mix only on request. The original separate
    /// tracks stay in SQLite. A running session is a snapshot of committed blocks.
    func recording(session: UUID, directory: URL = recordingDirectory) async throws -> URL {
        let key = session.uuidString
        let pieces = try await queue.read { db in
            try Row.fetchAll(db, sql: """
                SELECT id,captured_at,duration,source FROM audio_chunks
                WHERE session_id=? ORDER BY captured_at,id
                """, arguments: [key]).map {
                Piece(id: $0["id"], start: $0["captured_at"], duration: $0["duration"], source: $0["source"])
            }
        }
        guard let first = pieces.first else { throw ArchiveError.noRecording }
        let fm = FileManager.default
        let folder = directory.appendingPathComponent(key, isDirectory: true)
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "yyyy-MM-dd HH.mm.ss"
        let date = formatter.string(from: Date(timeIntervalSince1970: first.start))
        let output = folder.appendingPathComponent("Pear \(date).m4a")
        let stamp = folder.appendingPathComponent(".snapshot")
        let version = Data("\(pieces.count)-\(pieces.map(\.id).max() ?? 0)".utf8)
        if fm.fileExists(atPath: output.path), (try? Data(contentsOf: stamp)) == version {
            return output
        }
        try fm.createDirectory(at: folder, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        let work = fm.temporaryDirectory.appendingPathComponent("pear-mix-" + UUID().uuidString, isDirectory: true)
        try fm.createDirectory(at: work, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        defer { try? fm.removeItem(at: work) }

        // AVFoundation retains references to the source files until export.
        // Do not hold a database transaction or every audio blob during encoding.
        let composition = AVMutableComposition()
        var tracks: [String: AVMutableCompositionTrack] = [:]
        for piece in pieces {
            try Task.checkCancellation()
            let bytes = try await queue.read { db in
                try Data.fetchOne(db, sql: "SELECT audio FROM audio_chunks WHERE id=? AND session_id=?",
                                  arguments: [piece.id, key])
            }
            guard let bytes else { throw ArchiveError.noRecording }
            let url = work.appendingPathComponent("\(piece.id).m4a")
            try bytes.write(to: url)
            let asset = AVURLAsset(url: url)
            guard let input = try await asset.loadTracks(withMediaType: .audio).first,
                  let track = tracks[piece.source] ?? composition.addMutableTrack(
                    withMediaType: .audio, preferredTrackID: kCMPersistentTrackID_Invalid
                  ) else { throw ArchiveError.mixFailed }
            tracks[piece.source] = track
            let range = try await input.load(.timeRange)
            let duration = min(range.duration, CMTime(seconds: piece.duration, preferredTimescale: 48000))
            let position = CMTime(seconds: piece.start - first.start, preferredTimescale: 48000)
            try track.insertTimeRange(CMTimeRange(start: range.start, duration: duration),
                                      of: input, at: position)
        }

        let mix = AVMutableAudioMix()
        mix.inputParameters = tracks.values.map { track in
            let params = AVMutableAudioMixInputParameters(track: track)
            params.setVolume(1 / Float(tracks.count), at: .zero)
            return params
        }
        guard let exporter = AVAssetExportSession(asset: composition, presetName: AVAssetExportPresetAppleM4A)
        else { throw ArchiveError.mixFailed }
        exporter.audioMix = mix
        let result = work.appendingPathComponent("session.m4a")
        try await exporter.export(to: result, as: .m4a)
        try fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: result.path)
        try Task.checkCancellation()
        // Pair publication with the same database lock used by session deletion.
        // A deleted session must not leave a recording behind after a slow export.
        try await queue.write { db in
            let fm = FileManager.default
            guard try Int.fetchOne(db, sql: "SELECT 1 FROM sessions WHERE id=?", arguments: [key]) == 1
            else { throw ArchiveError.noRecording }
            if fm.fileExists(atPath: output.path) {
                _ = try fm.replaceItemAt(output, withItemAt: result)
            } else {
                try fm.moveItem(at: result, to: output)
            }
            try version.write(to: stamp, options: .atomic)
        }
        return output
    }
}
