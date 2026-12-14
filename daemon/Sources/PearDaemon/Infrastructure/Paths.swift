import Foundation

/// Standard file system paths for the daemon.
public enum DaemonPaths {
    /// Base directory: ~/Library/Application Support/Pear/
    public static var baseDirectory: URL {
        let appSupport = FileManager.default.urls(
            for: .applicationSupportDirectory,
            in: .userDomainMask
        ).first!
        return appSupport.appendingPathComponent("Pear", isDirectory: true)
    }

    /// Database path: ~/Library/Application Support/Pear/pear.sqlite
    public static var databaseURL: URL {
        baseDirectory.appendingPathComponent("pear.sqlite")
    }

    /// Settings path: ~/Library/Application Support/Pear/settings.json
    public static var settingsURL: URL {
        baseDirectory.appendingPathComponent("settings.json")
    }

    /// Socket path: ~/Library/Application Support/Pear/pear.sock
    public static var socketPath: String {
        baseDirectory.appendingPathComponent("pear.sock").path
    }

    /// PID file path: ~/Library/Application Support/Pear/pear.pid
    public static var pidFilePath: String {
        baseDirectory.appendingPathComponent("pear.pid").path
    }

    /// Ensure the base directory exists.
    public static func ensureBaseDirectory() throws {
        try FileManager.default.createDirectory(
            at: baseDirectory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
    }
}
