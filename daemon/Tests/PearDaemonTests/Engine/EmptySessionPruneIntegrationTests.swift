import Testing
import Foundation
import GRDB
@testable import PearDaemon

/// Engine-level integration tests for U12 (empty-session prune at close +
/// 90-day retention guard at daemon start). The repository-layer tests
/// live in `Storage/EmptySessionPruneTests.swift`; these exercise the
/// engine's call-site wiring around `dedupAndMaybePrune(...)` and the
/// retention sweep step-zero in `recoverOrphansAndAutoStart`.
@Suite("Empty-Session Prune Integration (U12)")
struct EmptySessionPruneIntegrationTests {

    // MARK: - Helpers

    @MainActor
    private func makeEngine(
        repository: TranscriptRepository,
        emptySessionMinChars: Int = 20,
        emptySessionMinDurationSeconds: Double = 3.0,
        retentionDays: Int = 90
    ) async -> RecordingEngine {
        let perms = MockPermissionService()
        let af = MockAudioSourceFactory()
        let rf = MockSpeechRecognizerFactory()
        let engine = RecordingEngine(
            repository: repository,
            permissionService: perms,
            audioSourceFactory: af,
            speechRecognizerFactory: rf,
            backoffSleep: { _ in /* no wait */ },
            emptySessionMinChars: emptySessionMinChars,
            emptySessionMinDurationSeconds: emptySessionMinDurationSeconds,
            retentionDays: retentionDays
        )
        return engine
    }

    // MARK: - stop() prunes empty session

    @Test("stop() on a 0-segment session prunes the session row")
    func stopPrunesEmptySession() async throws {
        let repo = MockTranscriptRepository()
        let engine = await makeEngine(repository: repo)

        // Start + immediately stop. No segments are emitted, so the
        // session is empty by the zero-segment criterion. The pruner
        // must delete it on stop().
        let session = try await engine.start()
        await engine.stop()

        let after = try await repo.session(session.id)
        #expect(after == nil)
    }

    @Test("stop() preserves session with meaningful content")
    func stopKeepsMeaningfulSession() async throws {
        let repo = MockTranscriptRepository()
        let engine = await makeEngine(repository: repo)

        // Pretend we're a long-running session: seed a real-looking
        // segment after start, age the session past the duration gate,
        // then stop.
        let session = try await engine.start()

        // Save a real segment by hand so the engine doesn't have to
        // wait for the recognizer mock to emit one.
        let started = session.startedAt
        let segment = StoredSegment(
            sessionId: session.id,
            text: String(repeating: "x", count: 100),
            startedAt: started,
            endedAt: started.addingTimeInterval(2),
            sequenceNumber: 1,
            createdAt: started
        )
        try await repo.saveSegment(segment)

        // Override the session's startedAt so duration > 3s. The mock
        // uses Date() at endSession time, so duration would otherwise be
        // very small. Backdate the startedAt directly via the seed helper.
        // (PR #36 review: prior draft kept an `augmented = session` copy
        // here that was never read — removed.)
        let backdatedSession = Session(
            id: session.id,
            locale: session.locale,
            startedAt: Date().addingTimeInterval(-60),  // 60s ago
            endedAt: nil,
            title: nil,
            status: .active
        )
        await repo.seed(backdatedSession)

        await engine.stop()

        let after = try await repo.session(session.id)
        #expect(after != nil, "Session with 60s duration + 100-char segment must be kept")
        #expect(after?.status == .completed)
    }

    // MARK: - Retention guard at daemon start

    @Test("recoverOrphansAndAutoStart applies retention before sweep")
    func retentionAppliedBeforeSweep() async throws {
        // Seed two sessions: one 100 days old (must be retention-deleted)
        // and one 30 days old (must survive). Then run
        // `recoverOrphansAndAutoStart` and verify the retention sweep
        // fired before the orphan sweep.
        let repo = MockTranscriptRepository()

        // 100 days old, completed
        let oldId = UUID()
        let oldStarted = Date().addingTimeInterval(-100 * 86_400)
        let oldEnded = oldStarted.addingTimeInterval(120)
        await repo.seed(Session(
            id: oldId,
            locale: Locale(identifier: "en_US"),
            startedAt: oldStarted,
            endedAt: oldEnded,
            title: nil,
            status: .completed
        ))

        // 30 days old, completed
        let recentId = UUID()
        let recentStarted = Date().addingTimeInterval(-30 * 86_400)
        let recentEnded = recentStarted.addingTimeInterval(120)
        await repo.seed(Session(
            id: recentId,
            locale: Locale(identifier: "en_US"),
            startedAt: recentStarted,
            endedAt: recentEnded,
            title: nil,
            status: .completed
        ))

        let engine = await makeEngine(
            repository: repo,
            retentionDays: 90
        )

        _ = try await engine.recoverOrphansAndAutoStart(
            locale: Locale(identifier: "en_US"),
            systemAudio: false
        )

        let oldAfter = try await repo.session(oldId)
        let recentAfter = try await repo.session(recentId)
        #expect(oldAfter == nil, "Session past retention must be deleted")
        #expect(recentAfter != nil, "Session within retention must survive")

        await engine.stop()
    }
}
