import ArgumentParser
import Foundation

/// Apply the normal migrations without capture, orphan recovery or settings changes.
struct PrepareDatabaseCommand: ParsableCommand {
    static let configuration = CommandConfiguration(
        commandName: "prepare-db",
        abstract: "Create or upgrade an explicit Pear database without starting capture."
    )

    @Option(name: .long, help: "Database file to prepare.")
    var dbPath: String

    func run() throws {
        let queue = try DatabaseConfiguration.makeQueue(at: URL(fileURLWithPath: dbPath))
        try queue.close()
    }
}
