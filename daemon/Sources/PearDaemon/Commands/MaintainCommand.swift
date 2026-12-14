import ArgumentParser
import Foundation

/// Separate from capture so the owning terminal can exit while the on-device
/// model finishes a title. Database checks always exclude active sessions.
struct MaintainCommand: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "maintain",
        abstract: "Generate missing session titles locally. Optionally remove closed sessions without text.")

    @Option var dbPath: String?
    @Option var session: String?
    @Flag(help: "Delete closed sessions without text and their audio. Retain any current pause.")
    var pruneEmpty = false

    func run() throws {
        let url = dbPath.map { URL(fileURLWithPath: $0) } ?? DaemonPaths.databaseURL
        guard FileManager.default.fileExists(atPath: url.path) else { throw ValidationError("Missing database") }
        let id = try session.map { value in
            guard let id = UUID(uuidString: value) else { throw ArchiveError.invalidSelection }
            return id
        }
        let prune = pruneEmpty
        Task {
            do {
                let archive = AudioArchive(queue: try DatabaseConfiguration.makeQueue(at: url))
                let stats = try await archive.maintain(session: id, pruneEmpty: prune)
                print("Titled \(stats.titled) sessions. Removed \(stats.removed) empty sessions.")
                Foundation.exit(0)
            } catch {
                FileHandle.standardError.write(Data("Session maintenance failed: \(error.localizedDescription)\n".utf8))
                Foundation.exit(1)
            }
        }
        dispatchMain()
    }

    /// Before both inputs drain only title generation is safe.
    static func schedule(_ id: UUID, database: URL, pruneEmpty: Bool) {
        let child = Process()
        child.executableURL = Bundle.main.executableURL ?? URL(fileURLWithPath: CommandLine.arguments[0])
        var args = ["maintain", "--db-path", database.path, "--session", id.uuidString]
        if pruneEmpty { args.append("--prune-empty") }
        child.arguments = args
        child.standardInput = FileHandle.nullDevice
        child.standardOutput = FileHandle.nullDevice
        child.terminationHandler = { process in
            if process.terminationStatus != 0 { DaemonLogger.daemon.error("Session maintenance failed") }
        }
        do { try child.run() }
        catch { DaemonLogger.daemon.error("Could not start session maintenance") }
    }
}
