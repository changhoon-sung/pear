// swift-tools-version: 6.2
// Pear macOS app — a native SwiftUI front-end to the pear-daemon.
//
// Zero external dependencies: SwiftUI, Network, and SQLite3 all ship in the
// macOS SDK. The app is a thin client of the daemon (same Unix socket + the
// same read-only SQLite the TUI uses) — it owns none of the capture or
// transcription logic.
//
// Two targets so the wire logic is unit-testable independent of the UI:
//   • PearCore — protocol, framing, socket client, daemon launcher, SQLite
//     reader, and the observable app model. No SwiftUI.
//   • PearApp  — the @main SwiftUI app: views, menu bar, design system.

import PackageDescription

let package = Package(
    name: "PearApp",
    platforms: [
        .macOS(.v26)
    ],
    products: [
        .executable(name: "PearApp", targets: ["PearApp"])
    ],
    targets: [
        .target(
            name: "PearCore",
            path: "Sources/PearCore"
        ),
        .executableTarget(
            name: "PearApp",
            dependencies: ["PearCore"],
            path: "Sources/PearApp"
        ),
        .testTarget(
            name: "PearCoreTests",
            dependencies: ["PearCore"],
            path: "Tests/PearCoreTests"
        )
    ]
)
