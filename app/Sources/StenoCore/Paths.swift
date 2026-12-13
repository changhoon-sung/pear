import Foundation

/// File-system locations shared with the daemon. Mirrors the daemon's
/// `DaemonPaths` so the app reads/writes the same socket, DB, and PID file.
public enum StenoPaths {
    /// `~/Library/Application Support/Pear/`
    public static var baseDirectory: URL {
        FileManager.default
            .urls(for: .applicationSupportDirectory, in: .userDomainMask)
            .first!
            .appendingPathComponent("Pear", isDirectory: true)
    }

    /// `~/Library/Application Support/Pear/pear.sock`
    public static var socketPath: String {
        baseDirectory.appendingPathComponent("pear.sock").path
    }

    /// `~/Library/Application Support/Pear/pear.sqlite`
    public static var databaseURL: URL {
        baseDirectory.appendingPathComponent("pear.sqlite")
    }

    /// `~/Library/Application Support/Pear/pear.pid`
    public static var pidFilePath: String {
        baseDirectory.appendingPathComponent("pear.pid").path
    }
}
