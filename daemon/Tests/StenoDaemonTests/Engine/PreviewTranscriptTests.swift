import Foundation
import GRDB
import Testing
@testable import StenoDaemon

struct PreviewTranscriptTests {
    private func result(_ text: String, _ start: Double, _ duration: Double, final: Bool) -> RecognizerResult {
        RecognizerResult(text: text, isFinal: final, source: .microphone,
                         audioStartSeconds: start, audioDurationSeconds: duration)
    }

    @Test func fastFinalNeverPublishesAndLatePreviewCannotReappear() {
        var join = PreviewTranscript()
        let draft = join.receive(result("wrong", 0, 2, final: true), from: .preview)
        #expect(draft.map(\.text) == ["wrong"])
        #expect(draft.allSatisfy { !$0.isFinal })
        let final = join.receive(result("correct", 0, 2, final: true), from: .accurate)
        #expect(final.map(\.text) == ["correct"])
        #expect(final.allSatisfy { $0.isFinal })
        let late = join.receive(result("wrong", 0, 2, final: false), from: .preview)
        #expect(late.isEmpty)
    }

    @Test func revisionsDoNotDuplicateWordsOrClearNewerPhrases() {
        var join = PreviewTranscript()
        _ = join.receive(result("good", 0, 1, final: false), from: .preview)
        _ = join.receive(result("good morning", 0, 2, final: true), from: .preview)
        let next = join.receive(result("next", 2, 1, final: false), from: .preview)
        #expect(next.map(\.text) == ["good morning next"])
        #expect(join.receive(result("good", 0, 1, final: false), from: .accurate).isEmpty)
        let committed = join.receive(result("Good morning.", 0, 2, final: true), from: .accurate)
        #expect(committed.map(\.text) == ["Good morning.", "next"])
        #expect(committed.map(\.isFinal) == [true,false])
    }

    @Test func previewFailureFallsBackWithoutPromotingDraft() {
        var join = PreviewTranscript()
        _ = join.receive(result("speculation", 0, 1, final: true), from: .preview)
        let clear = join.endPreview(source: .microphone)
        #expect(clear?.isFinal == false)
        #expect(clear?.text == "")
        let regular = join.receive(result("normal preview", 0, 2, final: false), from: .accurate)
        #expect(regular.map(\.text) == ["normal preview"])
        #expect(regular.first?.isFinal == false)
    }

    @Test func onlyAccurateFinalReachesFeed() async throws {
        let queue = try DatabaseConfiguration.makeInMemoryQueue()
        let repo = SQLiteTranscriptRepository(dbQueue: queue)
        let factory = MockSpeechRecognizerFactory()
        let delegate = MockRecordingEngineDelegate()
        let engine = RecordingEngine(repository: repo, permissionService: MockPermissionService(),
            audioSourceFactory: MockAudioSourceFactory(), speechRecognizerFactory: factory,
            delegate: delegate, lowLatencyTranscription: true)
        let live = try await engine.start()
        var join = PreviewTranscript()
        for r in join.receive(result("공무원들에게", 0, 2, final: true), from: .preview) { factory.micHandle.emit(r) }
        for _ in 0..<100 {
            if !(await delegate.partialTexts).isEmpty { break }
            try await Task.sleep(for: .milliseconds(5))
        }
        #expect(await delegate.partialTexts.last?.0 == "공무원들에게")
        #expect(try await repo.segments(for: live.id).isEmpty)
        let pending = try await queue.read { db in try Int.fetchOne(db, sql:"SELECT COUNT(*) FROM transcript_feed") }
        #expect(pending == 0)
        for r in join.receive(result("팀원들에게", 0, 2, final: true), from: .accurate) { factory.micHandle.emit(r) }
        await engine.stop()
        let texts = try await queue.read { db in
            try String.fetchAll(db,sql:"SELECT text FROM transcript_feed f JOIN segments s ON s.id=f.segment_id")
        }
        #expect(texts == ["팀원들에게"])
    }
}
