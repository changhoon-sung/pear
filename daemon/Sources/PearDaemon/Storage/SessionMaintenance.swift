import Foundation
import GRDB

extension AudioArchive {
    func savePlace(_ place: String, for session: UUID) async throws {
        let name = place.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty else { return }
        try await queue.write { db in
            try db.execute(sql: "UPDATE sessions SET location_name=? WHERE id=? AND location_name IS NULL",
                           arguments: [name, session.uuidString])
        }
    }

    struct MaintenanceResult {
        var titled = 0
        var removed = 0
    }

    /// Only final, nonblank speech counts. Re-transcriptions also protect a
    /// recording, even when the live recognizer delivered no text.
    private static func transcript(_ id: String, db: Database) throws -> String {
        let live = try String.fetchAll(db, sql: """
            SELECT text FROM segments WHERE sessionId=? ORDER BY captured_at,sequenceNumber
            """, arguments: [id])
        let text = live.joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
        if !text.isEmpty { return text }
        let revisions = try String.fetchAll(db, sql: """
            SELECT p.text FROM audio_chunks c JOIN archive_passages p ON p.chunk_id=c.id
            WHERE c.session_id=? ORDER BY p.created_at DESC,c.captured_at,p.offset
            """, arguments: [id])
        return revisions.joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// A paused capture has already drained. Only its current anchor may
    /// be discarded. The empty-session pass can win this race, in which case
    /// the recording is already gone and only the pause marker remains.
    func discardPaused(session id: UUID) async throws {
        try await queue.write { db in
            let key = id.uuidString
            guard let row = try SessionRecord.fetchOne(db, key: key) else {
                guard try Int.fetchOne(db, sql: "SELECT 1 FROM recording_pause WHERE session_id=?",
                                       arguments: [key]) == 1 else { throw ArchiveError.liveSessionChanged }
                return
            }
            guard row.status == "completed", row.pausedIndefinitely != 0 || row.pauseExpiresAt != nil
            else { throw ArchiveError.liveSessionChanged }
            try Self.detachPause(row, in: db)
            try Self.removeSession(id, in: db, recordingDirectory: Self.recordingDirectory)
        }
    }

    private static func detachPause(_ row: SessionRecord, in db: Database) throws {
        guard row.pausedIndefinitely != 0 || row.pauseExpiresAt != nil else { return }
        let key = row.id
        // Move the current pause and remove its recording atomically.
        // Historical pause flags must never override a newer session.
        try db.execute(sql: """
            INSERT OR REPLACE INTO recording_pause
            SELECT 1,id,COALESCE(endedAt,startedAt),pause_expires_at,paused_indefinitely
            FROM sessions WHERE id=? AND id=(
                SELECT id FROM sessions ORDER BY COALESCE(endedAt,startedAt) DESC,rowid DESC LIMIT 1
            ) AND NOT EXISTS (SELECT 1 FROM recording_pause WHERE paused_at>=?)
            """, arguments: [key, row.endedAt ?? row.startedAt])
        try db.execute(sql: "UPDATE sessions SET paused_indefinitely=0,pause_expires_at=NULL WHERE id=?",
                       arguments: [key])
    }

    /// Apply the duration setting only to an explicitly completed recording.
    /// A clock correction, missing end time or interrupted session cannot qualify.
    func removeShortSession(_ id: UUID, minimum: TimeInterval) async throws -> Bool {
        guard minimum.isFinite, minimum > 0 else { return false }
        return try await queue.write { db in
            guard let row = try SessionRecord.fetchOne(db, key: id.uuidString),
                  row.status == "completed", let end = row.endedAt,
                  end >= row.startedAt, end - row.startedAt < minimum else { return false }
            try Self.detachPause(row, in: db)
            try Self.removeSession(id, in: db, recordingDirectory: Self.recordingDirectory)
            return true
        }
    }

    /// Work on a snapshot of closed IDs. Recheck eligibility inside each
    /// transaction. Model inference must never keep the audio writer waiting.
    func maintain(session: UUID? = nil, pruneEmpty: Bool,
                  generate: @Sendable (String) async -> String = SessionTitle.generate) async throws -> MaintenanceResult {
        let ids: [UUID]
        if let session { ids = [session] }
        else {
            ids = try await queue.read { db in
                try String.fetchAll(db, sql: """
                    SELECT id FROM sessions WHERE status IN ('completed','interrupted')
                    ORDER BY startedAt DESC
                    """).compactMap(UUID.init(uuidString:))
            }
        }
        var stats = MaintenanceResult()
        for id in ids {
            try Task.checkCancellation()
            let key = id.uuidString
            let (text, removed, oldTitle) = try await queue.write { db -> (String, Bool, String?) in
                guard let row = try SessionRecord.fetchOne(db, key: key),
                      ["completed", "interrupted"].contains(row.status) else { return ("", false, nil) }
                let blank = row.title?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true
                if !blank && !pruneEmpty { return ("", false, nil) }
                let text = try Self.transcript(key, db: db)
                if text.isEmpty && pruneEmpty {
                    try Self.detachPause(row, in: db)
                    try Self.removeSession(id, in: db, recordingDirectory: Self.recordingDirectory)
                    return ("", true, nil)
                }
                return (blank ? text : "", false, row.title)
            }
            if removed { stats.removed += 1 }
            guard !text.isEmpty else { continue }
            let title = await generate(text).trimmingCharacters(in: .whitespacesAndNewlines)
            guard !title.isEmpty else { continue }
            stats.titled += try await queue.write { db in
                try db.execute(sql: """
                    UPDATE sessions SET title=? WHERE id=? AND title IS ?
                      AND status IN ('completed','interrupted')
                    """, arguments: [title, key, oldTitle])
                return db.changesCount
            }
        }
        return stats
    }
}
