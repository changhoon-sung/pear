import ArgumentParser
import Foundation

@main
struct PearDaemon: ParsableCommand {
    static let configuration = CommandConfiguration(
        commandName: "pear-daemon",
        abstract: "Headless recording, transcription, and archive daemon for Pear",
        version: PearVersion.current,
        subcommands: [RunCommand.self, PrepareDatabaseCommand.self, MaintainCommand.self, ArchiveCommand.self, StatusCommand.self, InstallCommand.self, UninstallCommand.self],
        defaultSubcommand: RunCommand.self
    )
}
