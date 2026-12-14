import Testing
import Foundation
@testable import PearDaemon

/// Tests for U10's `RecordingEngine.pause()` /
/// `resume()` actor methods + the wall-clock auto-resume timer + the
/// daemon-restart pause-state recovery (R-F privacy invariant).
@Suite("Pause/Resume Tests (U10)")
struct PauseTests {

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

    // MARK: - Happy paths

    @Test("pause() → indefinite, pauseExpiresAt nil, paused_indefinitely=1")
    func pauseIndefiniteHappyPath() async throws {
        let (engine, repo, _, _, _) = await makeEngine()

        let started = try await engine.start()
        let id = started.id

        try await engine.pause()

        let status = await engine.status
        #expect(status == .paused)

        let closed = try await repo.session(id)
        #expect(closed?.pausedIndefinitely == true)
        #expect(closed?.pauseExpiresAt == nil)
    }

    @Test("pauseStateChanged event emitted with correct fields on pause + resume")
    func pauseStateChangedEvents() async throws {
        let (engine, _, _, _, delegate) = await makeEngine()

        _ = try await engine.start()
        try await engine.pause()
        try await engine.resume()

        let events = await delegate.events
        let pauseEvents: [Bool] = events.compactMap {
            if case .pauseStateChanged(let paused) = $0 { return paused }
            return nil
        }
        #expect(pauseEvents == [true, false])
    }

    @Test("Explicit resume clears the previous pause marker")
    func resumeClearsPauseMarker() async throws {
        let (engine, repo, _, _, _) = await makeEngine()

        let started = try await engine.start()
        try await engine.pause()

        try await engine.resume()

        let status = await engine.status
        #expect(status == .recording)

        let current = await engine.currentSession
        #expect(current != nil)
        #expect(current?.id != started.id)

        // Pause state was cleared on the prior anchor.
        let prior = try await repo.session(started.id)
        #expect(prior?.pausedIndefinitely == false)
        #expect(prior?.pauseExpiresAt == nil)
    }

    @Test("resume while indefinitely paused opens fresh active session")
    func resumeWhileIndefinitelyPaused() async throws {
        let (engine, _, _, _, _) = await makeEngine()
        _ = try await engine.start()
        try await engine.pause()

        try await engine.resume()

        let status = await engine.status
        #expect(status == .recording)
    }

    // MARK: - Edge cases

    @Test("pause while already paused → reject")
    func pauseWhilePausedRejects() async throws {
        let (engine, _, _, _, _) = await makeEngine()
        _ = try await engine.start()
        try await engine.pause()

        await #expect(throws: RecordingEngineError.self) {
            try await engine.pause()
        }
    }

    @Test("resume while not paused → reject")
    func resumeWhileNotPausedRejects() async throws {
        let (engine, _, _, _, _) = await makeEngine()
        _ = try await engine.start()

        await #expect(throws: RecordingEngineError.self) {
            try await engine.resume()
        }
    }

    @Test("pause from .idle → reject")
    func pauseFromIdleRejects() async throws {
        let (engine, _, _, _, _) = await makeEngine()

        await #expect(throws: RecordingEngineError.self) {
            try await engine.pause()
        }
    }

    // MARK: - Daemon-restart pause-state recovery (privacy-critical)

    @Test("A legacy pause deadline restores an indefinite pause")
    func daemonRestartTimedPauseRestoresPausedState() async throws {
        let repo = MockTranscriptRepository()

        let pausedId = UUID()
        let originalPauseStart = Date().addingTimeInterval(-180)  // 3 min ago
        let expiresAt = originalPauseStart.addingTimeInterval(300)  // 5 min from then = 2 min from now
        await repo.seed(Session(
            id: pausedId,
            locale: Locale(identifier: "en_US"),
            startedAt: Date().addingTimeInterval(-3600),
            endedAt: originalPauseStart,
            title: nil,
            status: .completed,
            lastDedupedSegmentSeq: 0,
            pauseExpiresAt: expiresAt,
            pausedIndefinitely: false
        ))

        let (engine, _, _, _, delegate) = await makeEngine(repository: repo)

        _ = try await engine.recoverOrphansAndAutoStart(
            locale: Locale(identifier: "en_US"),
            systemAudio: false
        )

        let status = await engine.status
        #expect(status == .paused)

        // pauseStateChanged emitted with the correct fields.
        let events = await delegate.events
        #expect(events.contains { evt in
            if case .pauseStateChanged(true) = evt { return true }
            return false
        })
    }

    @Test("Daemon restart with paused_indefinitely=1 → engine restores .paused, NOT recording, no timer (privacy-critical)")
    func daemonRestartIndefinitePauseStaysPaused() async throws {
        let repo = MockTranscriptRepository()

        let pausedId = UUID()
        await repo.seed(Session(
            id: pausedId,
            locale: Locale(identifier: "en_US"),
            startedAt: Date().addingTimeInterval(-3600),
            endedAt: Date().addingTimeInterval(-1800),
            title: nil,
            status: .completed,
            lastDedupedSegmentSeq: 0,
            pauseExpiresAt: nil,
            pausedIndefinitely: true
        ))

        let (engine, _, _, _, _) = await makeEngine(repository: repo)

        _ = try await engine.recoverOrphansAndAutoStart(
            locale: Locale(identifier: "en_US"),
            systemAudio: false
        )

        let status = await engine.status
        #expect(status == .paused)
    }

    // MARK: - Sleep/wake while paused

    @Test("handleSystemWillSleep while paused → no-op (no gap stamped, status stays .paused)")
    func willSleepWhilePausedNoOp() async throws {
        let (engine, _, _, _, _) = await makeEngine()
        _ = try await engine.start()
        try await engine.pause()

        await engine.handleSystemWillSleep()

        let status = await engine.status
        #expect(status == .paused)
    }

    @Test("handleSystemDidWake while paused → no-op (no pipelines brought up)")
    func didWakeWhilePausedNoOp() async throws {
        let (engine, _, _, _, _) = await makeEngine()
        _ = try await engine.start()
        try await engine.pause()

        await engine.handleSystemDidWake()

        let status = await engine.status
        #expect(status == .paused)
        let current = await engine.currentSession
        #expect(current == nil)
    }

    // MARK: - Persistence-failure path

    @Test("setPauseState persistence error surfaces non-transient pause_state_unverifiable warning")
    func setPauseStatePersistenceFailureSurfacesWarning() async throws {
        let repo = MockTranscriptRepository()
        let (engine, _, _, _, delegate) = await makeEngine(repository: repo)

        _ = try await engine.start()

        // Inject a persistence error on the pause-state write.
        await repo.setSetPauseStateError(
            MockTranscriptRepository.InjectedError("simulated DB write failure")
        )

        try await engine.pause()

        // Engine still entered `.paused` in-memory, but a non-transient
        // pause_state_unverifiable warning was surfaced.
        let status = await engine.status
        #expect(status == .paused)

        let errors = await delegate.errors
        #expect(errors.contains(where: { $0.0.contains("pause_state_unverifiable") && $0.1 == false }))
    }

    // MARK: - Cluster-4 review fix (PR #37)

    /// Copilot finding: if a `demarcate()` is queued during `.recovering`
    /// and the user pauses before recovery completes, `pendingDemarcate`
    /// must NOT survive the pause — otherwise the queued boundary
    /// would fire on the next return-to-`.recording` after a future
    /// resume (a stale intent the user no longer expects).
    @Test("pause from .recovering clears pendingDemarcate so the queue does not survive")
    @MainActor
    func pauseClearsPendingDemarcate() async throws {
        // Build an engine with a failing recognizer + a stalled backoff
        // sleep so the engine sits in `.recovering` long enough to drive
        // the demarcate-queue + pause sequence.
        let rf = MockSpeechRecognizerFactory()
        rf.handle.errorToThrow = SpeechRecognitionError.recognitionFailed("test failure")

        let repo = MockTranscriptRepository()
        let perms = MockPermissionService()
        let af = MockAudioSourceFactory()
        let del = MockRecordingEngineDelegate()
        let engine = RecordingEngine(
            repository: repo,
            permissionService: perms,
            audioSourceFactory: af,
            speechRecognizerFactory: rf,
            delegate: del,
            backoffSleep: { _ in
                try await Task.sleep(for: .seconds(60))
            },
            emptySessionMinChars: 0,
            emptySessionMinDurationSeconds: 0
        )

        _ = try await engine.start()

        // Wait for the engine to enter `.recovering`.
        let entered = await waitFor(timeout: 1.0) {
            await engine.status == .recovering
        }
        #expect(entered, "engine should enter .recovering after recognizer error")

        // Queue a demarcate during recovering.
        _ = try await engine.demarcate()
        let queued = await engine.pendingDemarcateForTesting
        #expect(queued == true, "demarcate during .recovering should queue")

        // Pause now — the fix must clear `pendingDemarcate` synchronously
        // at the top of `pause()`.
        try await engine.pause()

        let cleared = await engine.pendingDemarcateForTesting
        #expect(cleared == false, "pause must clear pendingDemarcate so a stale boundary does not fire later")

        // And the engine is genuinely paused.
        let status = await engine.status
        #expect(status == .paused)
    }

    // MARK: - Helpers

    private func waitFor(
        timeout: TimeInterval,
        step: TimeInterval = 0.020,
        _ predicate: @Sendable () async -> Bool
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if await predicate() { return true }
            try? await Task.sleep(for: .milliseconds(Int(step * 1000)))
        }
        return false
    }
}
