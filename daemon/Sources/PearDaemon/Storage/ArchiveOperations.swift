import Foundation
import GRDB

enum ArchiveError: String, LocalizedError {
    case noRecording = "No saved audio for this session."
    case mixFailed = "Could not assemble the session recording."
    case noAudio = "No matching audio yet. Live audio is saved in 15-second blocks."
    case busy = "Select a completed recording. Active sessions and pause markers are protected."
    case missingKey = "Deepgram requires DEEPGRAM_API_KEY in the launching environment."
    case badResponse = "Deepgram transcription failed. Check your key, network and language."
    case playback = "Unable to play the selected audio."
    case liveSessionChanged = "The live session changed or is no longer recording. Nothing was discarded."
    case invalidSelection = "Choose a valid passage or session."
    var errorDescription: String? { rawValue }
}

struct ArchivePassage: Sendable {
    let text: String
    let offset: Double
    let duration: Double
}

public enum RecognitionModel: String, Codable, Sendable {
    case local
    case nova3 = "nova-3"
}

extension AudioArchive {
    struct Clip: Sendable {
        let audio: Data
        let offset: Double
        let duration: Double
    }

    func clips(for passage: UUID) async throws -> [Clip] {
        try await queue.read { db in
            let key = passage.uuidString
            let rows = try Row.fetchAll(db, sql: """
                WITH passage AS (
                    SELECT sessionId AS session_id, source, captured_at AS start,
                        captured_at + COALESCE(audio_end - audio_start, 3) AS end
                    FROM segments WHERE id = ?
                    UNION ALL
                    SELECT c.session_id, c.source, c.captured_at + p.offset,
                        c.captured_at + p.offset + p.duration
                    FROM archive_passages p JOIN audio_chunks c ON p.chunk_id=c.id WHERE p.id = ?
                ), tracks AS (
                    SELECT DISTINCT c.track_id, p.start, p.end
                    FROM passage p JOIN audio_chunks c ON p.session_id=c.session_id AND p.source=c.source
                    WHERE c.captured_at < p.end AND c.captured_at + c.duration > p.start
                )
                SELECT a.audio, MAX(0, p.start - a.captured_at) AS clip_offset,
                    MIN(p.end, a.captured_at + a.duration) - MAX(p.start, a.captured_at) AS length
                FROM tracks p JOIN audio_chunks a ON p.track_id=a.track_id
                WHERE a.captured_at < p.end AND a.captured_at + a.duration > p.start
                ORDER BY a.captured_at
                """, arguments: [key, key])
            guard !rows.isEmpty else { throw ArchiveError.noAudio }
            return rows.map { Clip(audio: $0["audio"], offset: $0["clip_offset"], duration: $0["length"]) }
        }
    }

    // Retain the pause anchor: deleting it could cause recording to resume on relaunch.
    func delete(session: UUID, recordingDirectory: URL = Self.recordingDirectory) async throws {
        try await queue.write { db in
            try Self.removeSession(session, in: db, recordingDirectory: recordingDirectory)
        }
    }

    static func removeSession(_ session: UUID, in db: Database, recordingDirectory: URL) throws {
        try db.execute(sql: """
            DELETE FROM sessions WHERE id=? AND status IN ('completed','interrupted')
                AND paused_indefinitely=0 AND pause_expires_at IS NULL
            """, arguments: [session.uuidString])
        guard db.changesCount == 1 else { throw ArchiveError.busy }
        let cache = recordingDirectory.appendingPathComponent(session.uuidString, isDirectory: true)
        // Finder exposes this directory. Never recursively delete unrelated files
        // the user may have placed next to a generated recording.
        let fm = FileManager.default
        if fm.fileExists(atPath: cache.path) {
            let files = try fm.contentsOfDirectory(at: cache, includingPropertiesForKeys: nil)
            for file in files where file.lastPathComponent == ".snapshot" ||
                file.lastPathComponent.wholeMatch(of: /Pear \d{4}-\d{2}-\d{2} \d{2}\.\d{2}\.\d{2}\.m4a/) != nil {
                try fm.removeItem(at: file)
            }
            _ = rmdir(cache.path)
        }
    }

    struct Chunk: Sendable {
        let id: Int64
        let audio: Data
        let duration: Double
    }

    // Read one block at a time. Never hold a transaction during recognition.
    // Publish only complete runs and keep revisions out of the live feed.
    func transcribe(
        session: UUID, model: RecognitionModel,
        recognize: @Sendable (Chunk, Locale, RecognitionModel) async throws -> [ArchivePassage]
    ) async throws -> Int {
        let key = session.uuidString
        let (locale, ids) = try await queue.read { db in
            guard let language = try String.fetchOne(db,
                sql: "SELECT locale FROM sessions WHERE id=? AND status IN ('completed','interrupted')",
                arguments: [key]) else { throw ArchiveError.busy }
            let ids = try Int64.fetchAll(db,
                sql: "SELECT id FROM audio_chunks WHERE session_id=? ORDER BY captured_at,source", arguments: [key])
            guard !ids.isEmpty else { throw ArchiveError.noAudio }
            return (Locale(identifier: language), ids)
        }
        var passages: [(Int64, ArchivePassage)] = []
        for id in ids {
            try Task.checkCancellation()
            let chunk = try await queue.read { db in
                guard let row = try Row.fetchOne(db, sql: """
                    SELECT audio, duration FROM audio_chunks WHERE id=? AND session_id=?
                    """, arguments: [id,key]) else { throw ArchiveError.noAudio }
                return Chunk(id: id, audio: row["audio"], duration: row["duration"])
            }
            for part in try await recognize(chunk, locale, model) {
                guard part.offset >= 0, part.offset < chunk.duration, part.duration > 0,
                      !part.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { continue }
                passages.append((id, ArchivePassage(text: part.text, offset: part.offset,
                    duration: min(chunk.duration - part.offset, part.duration))))
            }
        }
        let created = Date().timeIntervalSince1970
        try await queue.write { [passages] db in
            guard try db.existsSession(key) else { throw ArchiveError.noAudio }
            for (id, part) in passages {
                try db.execute(sql: """
                    INSERT INTO archive_passages(id,chunk_id,model,text,offset,duration,created_at)
                    VALUES (?,?,?,?,?,?,?)
                    """, arguments: [UUID().uuidString, id, model.rawValue, part.text,
                                     part.offset, part.duration, created])
            }
        }
        return passages.count
    }
}

private extension Database {
    func existsSession(_ id: String) throws -> Bool {
        try Int.fetchOne(self, sql: "SELECT 1 FROM sessions WHERE id=?", arguments: [id]) == 1
    }
}
