import Foundation
import GRDB
import Testing
@testable import StenoDaemon

struct PearPathsTests {
    @Test func defaultsAreIsolated() {
        #expect(DaemonPaths.databaseURL.path.hasSuffix("/Library/Application Support/Pear/pear.sqlite"))
        #expect(DatabaseConfiguration.defaultURL == DaemonPaths.databaseURL)
        #expect(DaemonPaths.socketPath.hasSuffix("/Pear/pear.sock"))
        #expect(DaemonPaths.pidFilePath.hasSuffix("/Pear/pear.pid"))
        #expect(DaemonPaths.settingsURL.path.hasSuffix("/Pear/settings.json"))
    }

    @Test func prepareOnlyCreatesTheRequestedDatabase() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: dir) }
        let file = dir.appendingPathComponent("test.sqlite")
        let command = try PrepareDatabaseCommand.parse(["--db-path", file.path])
        try command.run()
        try command.run()
        try DatabaseQueue(path: file.path).read { db in
            let sessions = try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM sessions")
            #expect(sessions == 0)
            #expect(try db.tableExists("audio_chunks"))
            #expect(try db.tableExists("transcript_feed"))
        }
    }
}
