import AVFoundation
import Speech

/// Owns conversion on the single audio-feed task. Every output, including
/// the converter's held-over tail, is delivered before the input ends.
enum AnalyzerAudioFeeder {
    enum ConversionError: Error { case unavailable, allocationFailed }

    static func feed(
        _ buffers: AsyncStream<AVAudioPCMBuffer>,
        inputFormat: AVAudioFormat,
        analyzerFormat: AVAudioFormat,
        into output: AsyncStream<AnalyzerInput>.Continuation,
        preview: AsyncStream<AnalyzerInput>.Continuation? = nil
    ) async throws {
        defer {
            output.finish()
            preview?.finish()
        }
        // AnalyzerInput is Sendable. Convert once and deliver the same input
        // to two independent streams, with no backpressure from the preview.
        func publish(_ input: AnalyzerInput) {
            output.yield(input)
            if case .dropped = preview?.yield(input) {
                // A lost chunk would shift the preview's time axis. Retire
                // it for this session instead of showing misaligned words.
                preview?.finish()
            }
        }
        if #available(macOS 27, *) {
            let converter = AnalyzerInputConverter(analyzerFormat: analyzerFormat)
            for await buffer in buffers {
                try Task.checkCancellation()
                // Capture sources yield independently owned buffers. The
                // converter may retain them across successive convert calls.
                for input in try converter.convert(buffer, at: nil) {
                    publish(input)
                }
            }
            try Task.checkCancellation()
            for input in try converter.flush() { publish(input) }
            return
        }

        // Runtime compatibility for macOS 26. New builds use the macOS 27 SDK.
        guard inputFormat != analyzerFormat else {
            for await buffer in buffers {
                try Task.checkCancellation()
                publish(AnalyzerInput(buffer: buffer))
            }
            return
        }
        guard let converter = AVAudioConverter(from: inputFormat, to: analyzerFormat) else {
            throw ConversionError.unavailable
        }
        converter.primeMethod = .none
        for await buffer in buffers {
            try Task.checkCancellation()
            var supplied = false
            let capacity = AVAudioFrameCount(ceil(Double(buffer.frameLength) * analyzerFormat.sampleRate / inputFormat.sampleRate)) + 32
            while true {
                guard let converted = AVAudioPCMBuffer(pcmFormat: analyzerFormat, frameCapacity: capacity) else {
                    throw ConversionError.allocationFailed
                }
                var error: NSError?
                let status = converter.convert(to: converted, error: &error) { _, inputStatus in
                    guard !supplied else { inputStatus.pointee = .noDataNow; return nil }
                    supplied = true
                    inputStatus.pointee = .haveData
                    return buffer
                }
                if let error { throw error }
                if converted.frameLength > 0 { publish(AnalyzerInput(buffer: converted)) }
                if status != .haveData || converted.frameLength == 0 { break }
            }
        }
        // Drain the legacy converter too; cancellation is never a request to
        // flush additional audio after the owning TUI has stopped capture.
        try Task.checkCancellation()
        while true {
            guard let tail = AVAudioPCMBuffer(pcmFormat: analyzerFormat, frameCapacity: 4096) else {
                throw ConversionError.allocationFailed
            }
            var error: NSError?
            let status = converter.convert(to: tail, error: &error) { _, state in
                state.pointee = .endOfStream
                return nil
            }
            if let error { throw error }
            if tail.frameLength > 0 { publish(AnalyzerInput(buffer: tail)) }
            if status != .haveData || tail.frameLength == 0 { break }
        }
    }
}
