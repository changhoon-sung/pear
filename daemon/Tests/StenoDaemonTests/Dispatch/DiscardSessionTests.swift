import Foundation
import GRDB
import Testing
@testable import StenoDaemon

struct DiscardSessionTests {
    @Test @MainActor func discardOnlyTheConfirmedLiveSession() async throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        let repo = SQLiteTranscriptRepository(dbQueue: queue)
        let saved = try await repo.createSession(locale: .current)
        try await repo.endSession(saved.id)
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: MockSpeechRecognizerFactory(),
            archive: AudioArchive(queue: queue),
            onSessionClosed: { _, _ in Issue.record("Discard must not schedule a title") })
        let dispatcher = CommandDispatcher(engine: engine, broadcaster: EventBroadcaster())
        let client = MockClientConnection()
        let live = try await engine.start()
        try await queue.write { db in
            for id in [saved.id, live.id] {
                try db.execute(sql: """
                    INSERT INTO segments(id,sessionId,text,startedAt,endedAt,captured_at,sequenceNumber,createdAt)
                    VALUES (?,?, 'test',1,2,1,1,2);
                    INSERT INTO audio_chunks(session_id,source,track_id,captured_at,duration,audio)
                    VALUES (?,'microphone','track',1,1,X'01');
                    INSERT INTO archive_passages VALUES (?,last_insert_rowid(),'local','revised',0,1,2);
                    """, arguments: [UUID().uuidString,id.uuidString,id.uuidString,UUID().uuidString])
            }
        }
        for request in [#"{"cmd":"discard"}"#, #"{"cmd":"discard","sessionId":"bad"}"#,
                        #"{"cmd":"discard","sessionId":"\#(saved.id)"}"#] {
            let command = try JSONDecoder().decode(DaemonCommand.self, from: Data(request.utf8))
            await dispatcher.handle(command, from: client)
            #expect(await client.sentResponses.last?.ok == false)
            #expect(await engine.currentSession?.id == live.id)
            #expect(await engine.status == .recording)
        }
        let request = #"{"cmd":"discard","sessionId":"\#(live.id)"}"#
        let command = try JSONDecoder().decode(DaemonCommand.self, from: Data(request.utf8))
        await dispatcher.handle(command, from: client)
        let response = try #require(await client.sentResponses.last)
        #expect(response.ok)
        #expect(response.sessionId == live.id.uuidString)
        #expect(response.recording == false)
        #expect(await engine.status == .idle)
        #expect(try await repo.session(live.id) == nil)
        #expect(try await repo.session(saved.id) != nil)
        try await queue.read { db in
            for table in ["segments","transcript_feed","audio_chunks","archive_passages"] {
                let count = try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM \(table)")
                #expect(count == 1)
            }
            let issues = try Row.fetchAll(db, sql: "PRAGMA foreign_key_check")
            #expect(issues.isEmpty)
        }
    }

    @Test @MainActor func discardPausedSessionEvenAfterEmptyCleanup() async throws {
        for empty in [false,true] {
            let queue = try DatabaseConfiguration.makeInMemoryQueue()
            let repo = SQLiteTranscriptRepository(dbQueue: queue)
            let archive = AudioArchive(queue: queue)
            let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
                audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: MockSpeechRecognizerFactory(),
                archive: archive)
            let first = try await engine.start()
            let live = try await engine.demarcate()
            if !empty {
                try await queue.write { db in
                    try db.execute(sql: """
                        INSERT INTO segments(id,sessionId,text,startedAt,endedAt,captured_at,sequenceNumber,createdAt)
                        VALUES ('sample',?,'example',1,2,1,1,2);
                        INSERT INTO audio_chunks(session_id,source,track_id,captured_at,duration,audio)
                        VALUES (?,'microphone','track',1,1,X'01');
                        """, arguments: [live.id.uuidString,live.id.uuidString])
                }
            }
            try await engine.pause(autoResumeSeconds: nil)
            if empty { _ = try await archive.maintain(session: live.id, pruneEmpty: true) }
            await #expect(throws: ArchiveError.liveSessionChanged) { try await engine.discard(session: first.id) }
            try await engine.discard(session: live.id)
            #expect(try await repo.session(first.id) != nil)
            #expect(try await repo.session(live.id) == nil)
            #expect(await engine.status == .paused)
            let blocks = try await queue.read { db in try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM audio_chunks") }
            #expect(blocks == 0)
            try await engine.resume()
            #expect(await engine.status == .recording)
            #expect(await engine.currentSession?.id != live.id)
            await engine.stop()
        }
    }
}
