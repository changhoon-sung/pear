import Foundation

/// A recording session container that groups related transcript segments.
public struct Session: Sendable, Codable, Identifiable, Equatable {
    /// Unique identifier for the session.
    public let id: UUID

    /// The most recently selected recognition locale for this session.
    public var locale: Locale

    /// When the session started.
    public let startedAt: Date

    /// When the session ended (nil if still active).
    public var endedAt: Date?

    /// Optional user-assigned or locally generated title for the session.
    public var title: String?
    public var locationName: String?

    /// Current status of the session.
    public var status: Status

    /// Cursor advanced by `DedupCoordinator` (U11). The mic-segment seq up to
    /// which dedup has evaluated this session. `0` means dedup has not run yet
    /// or there are no mic segments to evaluate.
    public var lastDedupedSegmentSeq: Int

    /// Read old pause markers as indefinite until explicit resume.
    public var pauseExpiresAt: Date?

    public var pausedIndefinitely: Bool

    /// Possible states for a session.
    public enum Status: String, Sendable, Codable {
        /// Session is currently recording.
        case active
        /// Session ended normally.
        case completed
        /// Session was interrupted (crash, force quit, etc.).
        case interrupted
    }

    public init(
        id: UUID = UUID(),
        locale: Locale,
        startedAt: Date = Date(),
        endedAt: Date? = nil,
        title: String? = nil,
        locationName: String? = nil,
        status: Status = .active,
        lastDedupedSegmentSeq: Int = 0,
        pauseExpiresAt: Date? = nil,
        pausedIndefinitely: Bool = false
    ) {
        self.id = id
        self.locale = locale
        self.startedAt = startedAt
        self.endedAt = endedAt
        self.title = title
        self.locationName = locationName
        self.status = status
        self.lastDedupedSegmentSeq = lastDedupedSegmentSeq
        self.pauseExpiresAt = pauseExpiresAt
        self.pausedIndefinitely = pausedIndefinitely
    }
}
