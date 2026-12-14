import Foundation
import GRDB
import Testing
@testable import PearDaemon

struct SessionContextTests {
    @Test func maintainOnlyClosedSessions() async throws {
        let db = try DatabaseConfiguration.makeInMemoryQueue()
        let ids = (0..<8).map { _ in UUID() }
        try await db.write { db in
            for (i, id) in ids.enumerated() {
                try db.execute(sql: """
                    INSERT INTO sessions(id,locale,startedAt,createdAt,status,paused_indefinitely,title)
                    VALUES (?,'en-US',1,1,?,?,?)
                    """, arguments: [id.uuidString, i == 0 ? "active" : i == 2 ? "interrupted" : "completed",
                                     i == 3 ? 1 : 0, i == 4 ? "Existing" : nil])
                try db.execute(sql: """
                    INSERT INTO audio_chunks(session_id,source,track_id,captured_at,duration,audio)
                    VALUES (?,'microphone','track',1,1,X'01')
                    """, arguments: [id.uuidString])
                if i == 5 {
                    try db.execute(sql: """
                        INSERT INTO archive_passages VALUES ('rev',last_insert_rowid(),'local','Revised only',0,1,10)
                        """)
                }
                if [2,4,6,7].contains(i) {
                    try db.execute(sql: """
                        INSERT INTO segments(id,sessionId,text,startedAt,endedAt,captured_at,sequenceNumber,createdAt)
                        VALUES (?,?,?,1,2,1,1,1)
                        """, arguments: [UUID().uuidString,id.uuidString,i == 6 ? " \n\t" : "Hello"])
                }
            }
        }
        let archive = AudioArchive(queue: db)
        let stats = try await archive.maintain(pruneEmpty: true) { text in "Title " + text }
        #expect(stats.removed == 3)
        #expect(stats.titled == 3)
        let second = try await archive.maintain(pruneEmpty: true) { _ in Issue.record("retitled"); return "" }
        #expect(second.removed == 0 && second.titled == 0)
        try await db.read { db in
            #expect(try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM audio_chunks") == 5)
            #expect(try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM sessions WHERE status='active'") == 1)
            #expect(try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM sessions WHERE paused_indefinitely=1") == 0)
            let titles = try String.fetchAll(db,sql:"SELECT title FROM sessions WHERE title IS NOT NULL ORDER BY title")
            #expect(titles == ["Existing", "Title Hello", "Title Hello", "Title Revised only"])
            #expect(try Int.fetchOne(db, sql:"SELECT COUNT(*) FROM archive_passages") == 1)
            #expect(try Int.fetchOne(db, sql:"SELECT COUNT(location_name) FROM sessions") == 0)
        }
    }

    @Test func openedSessionGetsOnlyItsOwnPlace() async throws {
        let db = try DatabaseConfiguration.makeInMemoryQueue()
        let repo = SQLiteTranscriptRepository(dbQueue: db)
        let first = try await repo.createSession(locale: Locale(identifier: "en"))
        let second = try await repo.closeAndOpenSession(closingId: first.id, locale: first.locale)
        let archive = AudioArchive(queue: db)
        try await archive.savePlace("Library", for: second.id)
        try await archive.savePlace("Elsewhere", for: second.id)
        try await archive.savePlace("   ", for: first.id)
        #expect(try await repo.session(first.id)?.locationName == nil)
        #expect(try await repo.session(second.id)?.locationName == "Library")
    }

    @Test func emptyPausedSessionLeavesOnlyAResumeMarker() async throws {
        for indefinite in [true,false] {
            let db = try DatabaseConfiguration.makeInMemoryQueue()
            let archive = AudioArchive(queue: db)
            let repo = SQLiteTranscriptRepository(dbQueue: db)
            let session = try await repo.createSession(locale: Locale(identifier: "en"))
            try await repo.endSession(session.id)
            let expiry: Date? = indefinite ? nil : Date().addingTimeInterval(300)
            if let expiry {
                // Simulate a session saved before manual-only pauses.
                try await db.write { db in
                    try db.execute(sql: "UPDATE sessions SET pause_expires_at=? WHERE id=?",
                                   arguments: [expiry.timeIntervalSince1970, session.id.uuidString])
                }
            } else {
                try await repo.setPauseState(sessionId: session.id)
            }
            let stats = try await archive.maintain(pruneEmpty: true)
            #expect(stats.removed == 1)
            #expect(try await repo.allSessions().isEmpty)
            let restarted = SQLiteTranscriptRepository(dbQueue: db)
            let anchor = try #require(try await restarted.mostRecentlyModifiedSession())
            #expect(anchor.id == session.id)
            #expect(anchor.pausedIndefinitely == indefinite)
            #expect(anchor.pauseExpiresAt?.timeIntervalSince1970 == expiry?.timeIntervalSince1970)
            try await restarted.clearPauseState(sessionId: anchor.id)
            #expect(try await restarted.mostRecentlyModifiedSession() == nil)
        }
    }

    @Test func locationNeverUsesNumberedAddressAsLabel() {
        #expect(SessionPlace.label(name: "100 Main St", city: "Seattle") == "Seattle")
        #expect(SessionPlace.label(name: " Central Library ", city: "Seattle") == "Central Library")
        #expect(SessionPlace.label(name: nil, city: nil) == nil)
    }

    @Test @MainActor func lifecycleHooksOnlyRunForNewAndClosedSessions() async throws {
        let db = try DatabaseConfiguration.makeInMemoryQueue()
        let (openings, newSession) = AsyncStream<UUID>.makeStream()
        let (closings, closed) = AsyncStream<(UUID,Bool)>.makeStream()
        let repo = SQLiteTranscriptRepository(dbQueue: db) { id in newSession.yield(id) }
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: MockSpeechRecognizerFactory(),
            archive: AudioArchive(queue: db), onSessionClosed: { id,wait in closed.yield((id,wait)) })
        let first = try await engine.start()
        let second = try await engine.demarcate()
        await engine.stop()
        newSession.finish()
        closed.finish()
        var opened: [UUID] = []
        var finalized: [UUID] = []
        var pendingFinals: [Bool] = []
        for await id in openings { opened.append(id) }
        for await (id, pending) in closings { finalized.append(id); pendingFinals.append(pending) }
        #expect(opened == [first.id, second.id])
        #expect(finalized == opened)
        #expect(pendingFinals == [false, false]) // Both sessions drained without speech.
    }

    @Test func titleDoesNotReplaceAnEditMadeDuringGeneration() async throws {
        let db = try DatabaseConfiguration.makeInMemoryQueue()
        let archive = AudioArchive(queue: db)
        let repo = SQLiteTranscriptRepository(dbQueue: db)
        let session = try await repo.createSession(locale: Locale(identifier: "en"))
        try await db.write { db in
            try db.execute(sql: """
                INSERT INTO segments(id,sessionId,text,startedAt,endedAt,captured_at,sequenceNumber,createdAt)
                VALUES ('id',?,'ok',1,2,1,1,1)
                """,arguments: [session.id.uuidString])
        }
        try await repo.endSession(session.id)
        let stats = try await archive.maintain(pruneEmpty: true) { _ in
            try? await db.write { db in try db.execute(sql: "UPDATE sessions SET title='Manual'") }
            return "Generated"
        }
        #expect(stats.titled == 0 && stats.removed == 0)
        #expect(try await repo.session(session.id)?.title == "Manual")
    }
}

extension SessionContextTests {
    @Test @MainActor func minimumDurationOnlyAppliesToNewCompletedSessionsWhenEnabled() async throws {
        for minimum in [0.0, 60.0] {
            let db = try DatabaseConfiguration.makeInMemoryQueue()
            let repo = SQLiteTranscriptRepository(dbQueue: db)
            let existing = try await repo.createSession(locale: .current)
            try await repo.endSession(existing.id)
            let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
                audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: MockSpeechRecognizerFactory(),
                emptySessionMinDurationSeconds: minimum, archive: AudioArchive(queue: db))
            let session = try await engine.start()
            await engine.handleRecognizerResult(RecognizerResult(text: "yes", isFinal: true), offset: 0)
            try await engine.pause()
            let saved = try await repo.session(session.id)
            #expect((saved == nil) == (minimum > 0))
            let rows = try await repo.segments(for: session.id)
            #expect(rows.count == (minimum == 0 ? 1 : 0))
            #expect(try await repo.session(existing.id) != nil)
            let anchor = try #require(try await repo.mostRecentlyModifiedSession())
            #expect(anchor.pausedIndefinitely)
            #expect(anchor.id == session.id)
            try await engine.resume()
            await engine.stop()
        }
    }
}

extension SessionContextTests {
    @Test func shortRecordingRuleRequiresKnownDurationAndStrictCutoff() async throws {
        let db = try DatabaseConfiguration.makeInMemoryQueue()
        let archive = AudioArchive(queue: db)
        for (status, end) in [("active", 11.0), ("completed", 15.0), ("interrupted", 12.0), ("completed", 9.0)] {
            let id = UUID()
            try await db.write { db in
                try db.execute(sql: """
                    INSERT INTO sessions(id,locale,startedAt,endedAt,createdAt,status)
                    VALUES (?,'en-US',10,?,10,?)
                    """, arguments: [id.uuidString, end, status])
            }
            let removed = try await archive.removeShortSession(id, minimum: 5)
            #expect(!removed)
        }
    }
}
