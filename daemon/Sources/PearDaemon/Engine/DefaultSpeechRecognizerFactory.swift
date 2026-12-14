@preconcurrency import AVFoundation
import CoreMedia
import Foundation
import Speech

/// The fastResults preference controls the optional preview only.
/// Always use an independent full-context analyzer for committed text.
public final class DefaultSpeechRecognizerFactory: SpeechRecognizerFactory, Sendable {
    private let fastResults: Bool

    public init(fastResults: Bool = false) { self.fastResults = fastResults }

    public func makeRecognizer(locale: Locale, format: AVAudioFormat, source: AudioSourceType)
        async throws -> SpeechRecognizerHandle {
        DefaultSpeechRecognizerHandle(locale: locale, inputFormat: format, source: source, fastResults: fastResults)
    }

    public func makeRecognizer(locale: Locale, format: AVAudioFormat, source: AudioSourceType, fastResults: Bool)
        async throws -> SpeechRecognizerHandle {
        DefaultSpeechRecognizerHandle(locale: locale, inputFormat: format, source: source, fastResults: fastResults)
    }
}

/// A single SpeechAnalyzer with both modules can coalesce their timing.
/// Separate analyzers keep the short-context preview genuinely independent.
final class DefaultSpeechRecognizerHandle: SpeechRecognizerHandle, @unchecked Sendable {
    private let inputFormat: AVAudioFormat
    private let source: AudioSourceType
    private let accurate: SpeechPass
    private let preview: SpeechPass?

    init(locale: Locale, inputFormat: AVAudioFormat, source: AudioSourceType, fastResults: Bool = false) {
        self.inputFormat = inputFormat
        self.source = source
        accurate = SpeechPass(locale: locale, fast: false)
        preview = fastResults ? SpeechPass(locale: locale, fast: true) : nil
    }

    func transcribe(buffers: AsyncStream<AVAudioPCMBuffer>)
        -> AsyncThrowingStream<RecognizerResult, Error> {
        // Transfer the non-Sendable PCM stream to exactly one conversion task.
        struct Input: @unchecked Sendable { let buffers: AsyncStream<AVAudioPCMBuffer> }
        let input = Input(buffers: buffers)
        return AsyncThrowingStream { continuation in
            let sink = SpeechOutput(continuation)
            let task = Task.detached { [self] in
                let format = await SpeechAnalyzer.bestAvailableAudioFormat(
                    compatibleWith: [accurate.transcriber]) ?? inputFormat
                do {
                    try await withThrowingTaskGroup(of: Void.self) { group in
                        group.addTask { [self] in
                            try await AnalyzerAudioFeeder.feed(
                                input.buffers, inputFormat: inputFormat, analyzerFormat: format,
                                into: accurate.writer, preview: preview?.writer)
                        }
                        group.addTask { [self] in
                            try await accurate.run(source: source, lane: .accurate, to: sink)
                        }
                        if let preview {
                            group.addTask { [source] in
                                do {
                                    try await preview.run(source: source, lane: .preview, to: sink)
                                } catch {
                                    // A preview error must never restart or replace the
                                    // accurate pass. Fall back to its volatile results.
                                    preview.writer.finish()
                                    await sink.previewEnded(source: source)
                                    await preview.analyzer.cancelAndFinishNow()
                                }
                            }
                        }
                        while try await group.next() != nil {}
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }

    func stop() async {
        // Only the accurate pass needs to drain its final results.
        if let preview { await preview.analyzer.cancelAndFinishNow() }
        try? await accurate.analyzer.finalizeAndFinishThroughEndOfInput()
    }
}

/// Serialize callbacks from the two analyzers before handing events to the
/// recording engine, which only stores and publishes isFinal events.
private actor SpeechOutput {
    private let output: AsyncThrowingStream<RecognizerResult, Error>.Continuation
    private var transcript = PreviewTranscript()

    init(_ output: AsyncThrowingStream<RecognizerResult, Error>.Continuation) {
        self.output = output
    }

    func previewEnded(source: AudioSourceType) {
        if let clear = transcript.endPreview(source: source) { output.yield(clear) }
    }

    func emit(_ result: RecognizerResult, from lane: PreviewTranscript.Lane) {
        for event in transcript.receive(result, from: lane) { output.yield(event) }
    }
}

private struct SpeechPass: Sendable {
    let analyzer: SpeechAnalyzer
    let transcriber: SpeechTranscriber
    let input: AsyncStream<AnalyzerInput>
    let writer: AsyncStream<AnalyzerInput>.Continuation

    init(locale: Locale, fast: Bool) {
        transcriber = SpeechTranscriber(
            locale: locale, transcriptionOptions: [],
            reportingOptions: fast ? [.volatileResults, .fastResults] : [.volatileResults],
            attributeOptions: [])
        analyzer = SpeechAnalyzer(modules: [transcriber])
        (input, writer) = AsyncStream<AnalyzerInput>.makeStream(
            bufferingPolicy: fast ? .bufferingOldest(128) : .unbounded)
    }

    func run(source: AudioSourceType, lane: PreviewTranscript.Lane, to sink: SpeechOutput) async throws {
        try await withThrowingTaskGroup(of: Void.self) { group in
            group.addTask {
                for try await result in transcriber.results {
                    let start = CMTimeGetSeconds(result.range.start)
                    let duration = CMTimeGetSeconds(result.range.duration)
                    let event = RecognizerResult(
                        text: String(result.text.characters), isFinal: result.isFinal, source: source,
                        audioStartSeconds: start.isFinite ? start : nil,
                        audioDurationSeconds: duration.isFinite ? duration : nil)
                    await sink.emit(event, from: lane)
                }
            }
            group.addTask {
                try await Task { @MainActor in
                    try await analyzer.start(inputSequence: input)
                }.value
            }
            while try await group.next() != nil {}
        }
    }
}
