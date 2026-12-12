import Foundation
import GRDB
import Testing
@testable import StenoDaemon

struct ArchiveOperationsTests {
    @Test func clipsOverlapAndRevisionsStayOutOfLiveFeed() async throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        let archive = AudioArchive(queue: queue)
        let session = UUID(), segment = UUID()
        try await queue.write { db in
            try db.execute(sql: """
                INSERT INTO sessions(id, locale, startedAt, createdAt) VALUES (?, 'en', 10, 10);
                INSERT INTO segments(id,sessionId,source,text,startedAt,endedAt,captured_at,audio_start,audio_end,sequenceNumber,createdAt)
                VALUES (?,?,'microphone','original',60,61,24,14,17,1,61);
                INSERT INTO audio_chunks(session_id, source, track_id, captured_at, duration, audio)
                VALUES (?,'microphone','mic',10,15,X'01'), (?,'microphone','mic',25,15,X'02'), (?,'systemAudio','sys',25,15,X'03');
                """, arguments: [session.uuidString,segment.uuidString,session.uuidString,
                                 session.uuidString,session.uuidString,session.uuidString])
        }
        let clips = try await archive.clips(for: segment)
        #expect(clips.map(\.offset) == [14,0])
        #expect(clips.map(\.duration) == [1,2])
        #expect(clips.map(\.audio) == [Data([1]), Data([2])])
        await #expect(throws: ArchiveError.self) { try await archive.delete(session: session) }
        try await queue.write { db in try db.execute(sql: "UPDATE sessions SET status='completed'") }
        let count = try await archive.transcribe(session: session, model: .local) { chunk, _, model in
            #expect(model == .local)
            return [ArchivePassage(text: "revised", offset: 1, duration: 3)]
        }
        #expect(count == 3)
        let revision = try await queue.read { db -> String? in
            let feed = try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM transcript_feed")
            #expect(feed == 1)
            #expect(try String.fetchOne(db, sql: "SELECT text FROM segments") == "original")
            return try String.fetchOne(db, sql: "SELECT id FROM archive_passages WHERE chunk_id=2")
        }
        let revisedID = try #require(UUID(uuidString: revision ?? ""))
        #expect(try await archive.clips(for: revisedID).map(\.offset) == [1])
        try await archive.delete(session: session)
        try await queue.read { db in
            for table in ["segments","transcript_feed","audio_chunks","archive_passages"] {
                let count = try Int.fetchOne(db,sql:"SELECT COUNT(*) FROM \(table)")
                #expect(count == 0)
            }
        }
    }

    @Test func passageSpanningDemarcationStaysOnTheSameTrack() async throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        let session = UUID(), segment = UUID()
        try await queue.write { db in
            try db.execute(sql: """
                INSERT INTO sessions(id,locale,startedAt,createdAt) VALUES (?,'en',0,0),('fresh','en',5,5);
                INSERT INTO segments(id,sessionId,text,startedAt,endedAt,captured_at,audio_start,audio_end,sequenceNumber,createdAt)
                VALUES (?,?,'a phrase',7,8,4,4,7,1,8);
                INSERT INTO audio_chunks(session_id,source,track_id,captured_at,duration,audio)
                VALUES (?,'microphone','mic1',0,5,X'01'),('fresh','microphone','mic1',5,5,X'02'),
                       ('fresh','microphone','unrelated',5,5,X'03');
                """, arguments: [session.uuidString,segment.uuidString,session.uuidString,session.uuidString])
        }
        let clips = try await AudioArchive(queue: queue).clips(for: segment)
        #expect(clips.map(\.audio) == [Data([1]),Data([2])])
        #expect(clips.map(\.duration) == [1,2])
    }

    @Test func cloudSelectionIsExplicit() throws {
        #expect(try ArchiveCommand.parse(["transcribe", UUID().uuidString]).model == .local)
        #expect(throws: ArchiveError.self) { try Deepgram(key: "") }
        let request = try Deepgram(key: "fixture").request(locale: Locale(identifier: "ko-KR"), rate: 48000)
        #expect(request.url?.scheme == "wss")
        #expect(request.url?.query?.contains("language=ko") == true)
        #expect(request.url?.query?.contains("encoding=linear16") == true)
        let response = Data(#"{"type":"Results","start":0,"duration":2,"is_final":false,"channel":{"alternatives":[{"transcript":"Hi","words":[{"start":0.2,"end":1.4}]}]}}"#.utf8)
        let result = try #require(try Deepgram.result(response, source: .microphone))
        #expect(!result.isFinal)
        #expect(result.audioStartSeconds == 0.2)
        #expect(result.audioDurationSeconds == 1.2)
    }
}
