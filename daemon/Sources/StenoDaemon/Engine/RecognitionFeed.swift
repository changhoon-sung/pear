import AVFoundation

/// One per capture tap. A switch closes the old recognizer's input and queues
/// subsequent PCM for its successor while the old recognizer drains its finals.
/// Capture, archival and diarization continue on the original source clock.
final class RecognitionFeed: @unchecked Sendable {
    typealias Stream = AsyncStream<AVAudioPCMBuffer>

    let format: AVAudioFormat
    private let policy: Stream.Continuation.BufferingPolicy
    private let lock = NSLock()
    private var writer: Stream.Continuation?
    private var finished = false
    private var elapsed: TimeInterval = 0

    init(format: AVAudioFormat, policy: Stream.Continuation.BufferingPolicy) {
        self.format = format
        self.policy = policy
    }

    func nextInput() -> (stream: Stream, offset: TimeInterval) {
        let (stream, next) = Stream.makeStream(bufferingPolicy: policy)
        return lock.withLock {
            writer?.finish()
            if finished { next.finish() } else { writer = next }
            return (stream, elapsed)
        }
    }

    /// Only the capture tap owns the buffer until it yields it to one consumer.
    func send(_ buffer: AVAudioPCMBuffer) -> TimeInterval {
        lock.withLock {
            let duration = Double(buffer.frameLength) / buffer.format.sampleRate
            nonisolated(unsafe) let pcm = buffer
            elapsed += duration
            if case .dropped(let old) = writer?.yield(pcm) {
                // The engine already accounts for shed audio in wall-clock time.
                let dropped = Double(old.frameLength) / old.format.sampleRate
                elapsed -= dropped
                return dropped
            }
            return 0
        }
    }

    func finish() {
        lock.withLock {
            finished = true
            writer?.finish()
            writer = nil
        }
    }
}
