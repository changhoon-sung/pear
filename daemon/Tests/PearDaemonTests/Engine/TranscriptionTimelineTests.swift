import Foundation
import Testing
@testable import PearDaemon

struct TranscriptionTimelineTests {
    private let anchor = Date(timeIntervalSince1970: 1_000)

    @Test func recognizerOffsetsAndSourceClocksAreIndependent() {
        var timeline = TranscriptionTimeline()
        timeline.start(.microphone, at: anchor, priorDuration: 0)
        timeline.start(.systemAudio, at: anchor.addingTimeInterval(20), priorDuration: 8)
        timeline.recordShed(2, from: .systemAudio)

        let system = RecognizerResult(text: "system", isFinal: true, source: .systemAudio,
                                      audioStartSeconds: 1, audioDurationSeconds: 3)
        let time = timeline.timing(for: system, offset: 5)
        #expect(time.capturedAt == anchor.addingTimeInterval(28))
        #expect(time.audioStart == 14)
        #expect(time.audioEnd == 17)

        let mic = RecognizerResult(text: "mic", isFinal: true, audioStartSeconds: 1, audioDurationSeconds: 3)
        #expect(timeline.timing(for: mic, offset: 0).capturedAt == anchor.addingTimeInterval(1))

        timeline.start(.systemAudio, at: anchor.addingTimeInterval(60), priorDuration: 17)
        let reopened = timeline.timing(for: system, offset: 0)
        #expect(reopened.capturedAt == anchor.addingTimeInterval(61))
        #expect(reopened.audioStart == 18)
    }

    @Test func missingOrEmptyRangesDoNotInventSpeakerIntervals() {
        var timeline = TranscriptionTimeline()
        timeline.start(.microphone, at: anchor, priorDuration: 5)
        let arrival = anchor.addingTimeInterval(100)
        let noStart = RecognizerResult(text: "late", isFinal: true, timestamp: arrival)
        let fallback = timeline.timing(for: noStart, offset: 20)
        #expect(fallback.capturedAt == arrival)
        #expect(fallback.audioStart == nil)
        #expect(fallback.audioEnd == nil)

        let empty = RecognizerResult(text: "short", isFinal: true, timestamp: arrival,
                                     audioStartSeconds: 1, audioDurationSeconds: 0)
        let point = timeline.timing(for: empty, offset: 20)
        #expect(point.capturedAt == anchor.addingTimeInterval(21))
        #expect(point.audioStart == nil)
        #expect(point.audioEnd == nil)
    }
}
