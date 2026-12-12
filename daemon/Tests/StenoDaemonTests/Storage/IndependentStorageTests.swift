import Foundation
import GRDB
import Testing
@testable import StenoDaemon

struct IndependentStorageTests {
    @Test func feedSurvivesDeletionAndLateFinals() throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        try queue.write { db in
            try db.execute(sql: """
                INSERT INTO sessions(id, locale, startedAt, createdAt) VALUES ('a','en',1,1), ('b','en',2,2);
                INSERT INTO segments(id, sessionId, text, startedAt, endedAt, sequenceNumber, createdAt)
                VALUES ('one','a','first',1,2,1,2), ('two','b','second',2,3,1,3);
                DELETE FROM sessions WHERE id='b';
                INSERT INTO segments(id, sessionId, text, startedAt, endedAt, sequenceNumber, createdAt)
                VALUES ('late','a','late',0,1,2,4);
                UPDATE segments SET speaker_id='x' WHERE id='late';
                """)
            let cursors = try Int.fetchAll(db, sql: "SELECT cursor FROM transcript_feed ORDER BY cursor")
            #expect(cursors == [1,3])
        }
    }
}
