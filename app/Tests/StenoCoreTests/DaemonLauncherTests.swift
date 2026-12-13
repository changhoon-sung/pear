import Testing
import Foundation
@testable import StenoCore

struct DaemonLauncherTests {

    @Test func prefersColocatedBinary() {
        let path = DaemonLauncher.resolveDaemonPath(
            env: ["PEAR_DAEMON_PATH": "/override/pear-daemon", "PATH": "/usr/bin"],
            home: "/Users/x",
            colocatedDir: "/Applications/Pear.app/Contents/MacOS",
            fileExists: { $0 == "/Applications/Pear.app/Contents/MacOS/pear-daemon" }
        )
        #expect(path == "/Applications/Pear.app/Contents/MacOS/pear-daemon")
    }

    @Test func fallsBackToEnvOverride() {
        let path = DaemonLauncher.resolveDaemonPath(
            env: ["PEAR_DAEMON_PATH": "/override/pear-daemon", "PATH": "/usr/bin"],
            home: "/Users/x",
            colocatedDir: "/nope",
            fileExists: { $0 == "/override/pear-daemon" }
        )
        #expect(path == "/override/pear-daemon")
    }

    @Test func fallsBackToLocalBin() {
        let path = DaemonLauncher.resolveDaemonPath(
            env: ["PATH": "/usr/bin"],
            home: "/Users/x",
            colocatedDir: nil,
            fileExists: { $0 == "/Users/x/.local/bin/pear-daemon" }
        )
        #expect(path == "/Users/x/.local/bin/pear-daemon")
    }

    @Test func searchesPathEntries() {
        let path = DaemonLauncher.resolveDaemonPath(
            env: ["PATH": "/a:/b:/c"],
            home: "/Users/x",
            colocatedDir: nil,
            fileExists: { $0 == "/b/pear-daemon" }
        )
        #expect(path == "/b/pear-daemon")
    }

    @Test func returnsNilWhenNothingFound() {
        let path = DaemonLauncher.resolveDaemonPath(
            env: ["PATH": "/a:/b"],
            home: "/Users/x",
            colocatedDir: "/nope",
            fileExists: { _ in false }
        )
        #expect(path == nil)
    }
}
