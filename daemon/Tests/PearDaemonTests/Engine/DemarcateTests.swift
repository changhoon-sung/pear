import Testing
import Foundation
@testable import PearDaemon

/// Tests for U10's `RecordingEngine.demarcate()` actor method — atomic
/// session boundary with timestamp-based segment routing.
@Suite("Demarcate Tests (U10)")
struct DemarcateTests {

    // MARK: - Engine assembly helper

    @MainActor
    private func makeEngine(
        repository: MockTranscriptRepository? = nil,
        delegate: MockRecordingEngineDelegate? = nil
    ) async -> (
        engine: RecordingEngine,
        repo: MockTranscriptRepository,
        audioFactory: MockAudioSourceFactory,
        recognizerFactory: MockSpeechRecognizerFactory,
        delegate: MockRecordingEngineDelegate
    ) {
        let repo = repository ?? MockTranscriptRepository()
        let perms = MockPermissionService()
        let af = MockAudioSourceFactory()
        let rf = MockSpeechRecognizerFactory()
        let del = delegate ?? MockRecordingEngineDelegate()

        let engine = RecordingEngine(
            repository: repo,
            permissionService: perms,
            audioSourceFactory: af,
            speechRecognizerFactory: rf,
            delegate: del,
            backoffSleep: { _ in },
            emptySessionMinChars: 0,
            emptySessionMinDurationSeconds: 0
        )
        return (engine, repo, af, rf, del)
    }

    // MARK: - Happy path

    @Test("demarcate during recording → current session ends, fresh session active, audio pipelines NOT torn down")
    func demarcateClosesAndOpensFreshSession() async throws {
        let (engine, repo, _, recognizerFactory, _) = await makeEngine()

        let started = try await engine.start()
        let initialId = started.id

        let fresh = try await engine.demarcate()
        #expect(fresh.id != initialId)

        // Status remains .recording — no audio teardown.
        let status = await engine.status
        #expect(status == .recording)

        // Closing session is now `completed` with endedAt set.
        let closed = try await repo.session(initialId)
        #expect(closed?.status == .completed)
        #expect(closed?.endedAt != nil)

        // Fresh session is active.
        let active = try await repo.session(fresh.id)
        #expect(active?.status == .active)

        // The mic recognizer was NOT stopped — pipelines continue.
        #expect(recognizerFactory.micHandle.stopCalled == false)
    }

    @Test("demarcate returns the new session and engine.currentSession matches")
    func demarcateReturnsAndUpdatesCurrentSession() async throws {
        let (engine, _, _, _, _) = await makeEngine()
        _ = try await engine.start()

        let fresh = try await engine.demarcate()
        let current = await engine.currentSession
        #expect(current?.id == fresh.id)
    }

    // MARK: - Edge cases

    @Test("demarcate while paused → reject")
    func demarcateWhilePausedRejects() async throws {
        let (engine, _, _, _, _) = await makeEngine()
        _ = try await engine.start()
        try await engine.pause()

        await #expect(throws: RecordingEngineError.self) {
            _ = try await engine.demarcate()
        }
    }

    @Test("demarcate from .idle → reject")
    func demarcateFromIdleRejects() async throws {
        let (engine, _, _, _, _) = await makeEngine()

        await #expect(throws: RecordingEngineError.self) {
            _ = try await engine.demarcate()
        }
    }

    // MARK: - Timestamp routing (the load-bearing scenario)

    @Test("Pre-T finalized segment routes to previous session; post-T routes to fresh session")
    func segmentTimestampRouting() async throws {
        let (engine, repo, _, recognizerFactory, _) = await makeEngine()

        let started = try await engine.start()
        let preDemarcateId = started.id

        // Allow pipelines to settle.
        try await Task.sleep(for: .milliseconds(20))

        let beforeT = Date()
        // Drive demarcate. T = nowProvider() inside the call, which is
        // ~now. We then emit two finalized segments: one with a startedAt
        // strictly BEFORE T, one strictly AFTER T.
        let fresh = try await engine.demarcate()

        // Pre-T segment — startedAt is well before the demarcate moment.
        let preFinal = RecognizerResult(
            text: "spoke before demarcate",
            isFinal: true,
            confidence: 0.9,
            timestamp: beforeT.addingTimeInterval(-1.0),
            source: .microphone
        )
        recognizerFactory.micHandle.emit(preFinal)

        // Wait for that segment to land.
        try await Task.sleep(for: .milliseconds(100))

        // Pre-T segment landed on the previous session.
        let prevSegments = try await repo.segments(for: preDemarcateId)
        #expect(prevSegments.contains(where: { $0.text == "spoke before demarcate" }))

        // Now emit a post-T segment with a timestamp clearly after the
        // demarcate moment.
        let postFinal = RecognizerResult(
            text: "spoke after demarcate",
            isFinal: true,
            confidence: 0.9,
            timestamp: Date().addingTimeInterval(1.0),
            source: .microphone
        )
        recognizerFactory.micHandle.emit(postFinal)

        try await Task.sleep(for: .milliseconds(100))

        let freshSegments = try await repo.segments(for: fresh.id)
        #expect(freshSegments.contains(where: { $0.text == "spoke after demarcate" }))

        // Pre-T text should NOT appear on the fresh session.
        #expect(!freshSegments.contains(where: { $0.text == "spoke before demarcate" }))
        // Post-T text should NOT appear on the previous session.
        let prevSegmentsAfter = try await repo.segments(for: preDemarcateId)
        #expect(!prevSegmentsAfter.contains(where: { $0.text == "spoke after demarcate" }))
    }

    // MARK: - Cluster-4 review fixes (PR #37)

    /// Copilot finding: `performDemarcate` ran `endSession` then
    /// `openFreshSession` as two separate writes with `try?` swallowing
    /// the close failure. A close-failure + open-success would leave
    /// two `status='active'` rows in the DB. The fix routes through a
    /// single atomic `closeAndOpenSession` repository method.
    @Test("demarcate: close-failure rolls back atomically (no two-active-rows invariant break)")
    func demarcateAtomicCloseAndOpen() async throws {
        let (engine, repo, _, _, _) = await makeEngine()
        let started = try await engine.start()

        // Inject a closeAndOpenSession error so the atomic call fails.
        await repo.setCloseAndOpenSessionError(MockTranscriptRepository.InjectedError("disk full"))

        await #expect(throws: (any Error).self) {
            _ = try await engine.demarcate()
        }

        // The original session must remain active — nothing was closed
        // and no new active row was inserted (atomic).
        let original = try await repo.session(started.id)
        #expect(original?.status == .active)
    }
}

extension DemarcateTests {
    @Test @MainActor func lateFinalsSurviveNewSpeechAndRepeatedBoundaries() async throws {
        let (engine, repo, _, _, _) = await makeEngine()
        let first = try await engine.start(systemAudio: true)
        let beforeFirst = Date().addingTimeInterval(-60)
        let second = try await engine.demarcate()
        let between = Date()
        try await Task.sleep(for: .milliseconds(5))
        let third = try await engine.demarcate()

        for (text, source, captured) in [
            ("third", AudioSourceType.microphone, Date()),
            ("second", .systemAudio, between),
            ("first", .microphone, beforeFirst)
        ] {
            await engine.handleRecognizerResult(
                RecognizerResult(text: text, isFinal: true, timestamp: captured, source: source), offset: 0)
        }
        #expect(await engine.segmentCount == 1)
        await engine.stop()
        for (session,text) in [(first,"first"), (second,"second"), (third,"third")] {
            let segments = try await repo.segments(for: session.id)
            #expect(segments.map(\.text) == [text])
        }
    }

    @Test @MainActor func pauseRoutesTheLastFinalBeforeClosing() async throws {
        let (engine, repo, _, recognizers, _) = await makeEngine()
        let first = try await engine.start()
        recognizers.micHandle.finalOnStop = RecognizerResult(
            text: "last words", isFinal: true, timestamp: Date().addingTimeInterval(-1))
        let second = try await engine.demarcate()
        try await engine.pause()
        #expect(try await repo.segments(for: first.id).count == 1)
        #expect(try await repo.segments(for: second.id).isEmpty)
        await engine.stop()
    }
}

extension DemarcateTests {
    @Test @MainActor func delayedAudioTimestampAndArchiveAgreeAcrossSplit() async throws {
        let db = try DatabaseConfiguration.makeInMemoryQueue()
        let repo = SQLiteTranscriptRepository(dbQueue: db)
        let (stream, notices) = AsyncStream<(UUID, Bool)>.makeStream()
        let boundary = Date().addingTimeInterval(5)
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: MockSpeechRecognizerFactory(),
            now: { boundary }, archive: AudioArchive(queue: db),
            onSessionClosed: { id, pending in notices.yield((id, pending)) })
        let first = try await engine.start(systemAudio: true)
        let second = try await engine.demarcate()
        let after = RecognizerResult(text: "new mic", isFinal: true,
                                     timestamp: boundary.addingTimeInterval(2), source: .microphone, audioStartSeconds: 6)
        let late = RecognizerResult(text: "old system", isFinal: true,
                                    timestamp: boundary.addingTimeInterval(30), source: .systemAudio, audioStartSeconds: 0)
        await engine.handleRecognizerResult(after, offset: 0)
        await engine.handleRecognizerResult(late, offset: 0)
        let old = try #require(try await repo.segments(for: first.id).first)
        #expect(old.text == "old system")
        #expect(await engine.sessionForAudio(at: old.capturedAt) == first.id)
        #expect(await engine.sessionForAudio(at: boundary) == second.id)
        #expect(try await repo.segments(for: second.id).map(\.text) == ["new mic"])
        await engine.stop()
        notices.finish()
        var eligible: [UUID] = []
        for await (id, pending) in stream where !pending { eligible.append(id) }
        #expect(eligible == [first.id, second.id])
        #expect(await engine.sessionBoundaries.isEmpty)
    }
}
