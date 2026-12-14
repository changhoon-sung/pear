import Foundation

/// Converts recognizer-relative timestamps into the two clocks used by Pear.
/// Access is serialized by RecordingEngine.
struct TranscriptionTimeline {
    struct Timing {
        let capturedAt: Date
        let audioStart: TimeInterval?
        let audioEnd: TimeInterval?
    }

    private struct Track {
        let anchor: Date
        let priorDuration: TimeInterval
        var shed: TimeInterval = 0
    }

    private var tracks: [AudioSourceType: Track] = [:]

    mutating func start(_ source: AudioSourceType, at anchor: Date, priorDuration: TimeInterval) {
        tracks[source] = Track(anchor: anchor, priorDuration: priorDuration)
    }

    mutating func recordShed(_ seconds: TimeInterval, from source: AudioSourceType) {
        tracks[source]?.shed += seconds
    }

    func timing(for result: RecognizerResult, offset: TimeInterval) -> Timing {
        guard let start = result.audioStartSeconds else {
            return Timing(capturedAt: result.timestamp, audioStart: nil, audioEnd: nil)
        }
        let track = tracks[result.source]
        // Session routing and lag use wall time. The recognizer skipped discarded
        // buffers, so add their duration back. This is approximate across a drop.
        let capturedAt = track.map {
            $0.anchor.addingTimeInterval(offset + start + $0.shed)
        } ?? result.timestamp

        // Speaker matching uses the frame clock. Reopening a source continues
        // from its last frame, excluding the time it was disabled. A missing or
        // zero duration cannot overlap a speaker window.
        guard let duration = result.audioDurationSeconds, duration > 0 else {
            return Timing(capturedAt: capturedAt, audioStart: nil, audioEnd: nil)
        }
        let position = (track?.priorDuration ?? 0) + offset + start
        return Timing(capturedAt: capturedAt, audioStart: position, audioEnd: position + duration)
    }
}
