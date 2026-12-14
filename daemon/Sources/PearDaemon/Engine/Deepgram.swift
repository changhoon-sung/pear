import AVFoundation
import Foundation

/// Only explicit Nova-3 selections open a connection. No credential, URL or
/// model choice is written to settings. Reject redirects for both transports.
struct Deepgram: SpeechRecognizerFactory {
    private let key: String

    init(key: String = ProcessInfo.processInfo.environment["DEEPGRAM_API_KEY"] ?? "") throws {
        guard !key.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { throw ArchiveError.missingKey }
        self.key = key
    }

    private final class NoRedirect: NSObject, URLSessionTaskDelegate {
        func urlSession(_ session: URLSession, task: URLSessionTask,
                        willPerformHTTPRedirection response: HTTPURLResponse,
                        newRequest request: URLRequest) async -> URLRequest? { nil }
    }

    private func session() -> URLSession {
        URLSession(configuration: .ephemeral, delegate: NoRedirect(), delegateQueue: nil)
    }

    func request(locale: Locale, rate: Double? = nil) throws -> URLRequest {
        var url = URLComponents()
        url.scheme = rate == nil ? "https" : "wss"
        url.host = "api.deepgram.com"
        url.path = "/v1/listen"
        var options = [
            "model": "nova-3", "punctuate": "true",
            "language": locale.language.languageCode?.identifier ?? "en",
            "mip_opt_out": "true"
        ]
        if let rate {
            options["sample_rate"] = String(Int(rate))
            options["channels"] = "1"
            options["encoding"] = "linear16"
            options["interim_results"] = "true"
            options["endpointing"] = "300"
        }
        url.queryItems = options.map { URLQueryItem(name: $0.key, value: $0.value) }
        guard let endpoint = url.url else { throw ArchiveError.badResponse }
        var request = URLRequest(url: endpoint)
        request.setValue("Token " + key, forHTTPHeaderField: "Authorization")
        if rate == nil {
            request.httpMethod = "POST"
            request.setValue("audio/mp4", forHTTPHeaderField: "Content-Type")
        }
        return request
    }

    private struct Channel: Decodable {
        struct Alternative: Decodable {
            struct Word: Decodable { let start, end: Double }
            let transcript: String
            let words: [Word]?
        }
        let alternatives: [Alternative]
    }

    func transcribe(_ chunk: AudioArchive.Chunk, locale: Locale) async throws -> [ArchivePassage] {
        struct Response: Decodable {
            struct Results: Decodable { let channels: [Channel] }
            let results: Results
        }
        let client = session()
        defer { client.invalidateAndCancel() }
        let (data, response) = try await client.upload(for: request(locale: locale), from: chunk.audio)
        guard (response as? HTTPURLResponse)?.statusCode == 200,
              let part = try JSONDecoder().decode(Response.self, from: data)
                .results.channels.first?.alternatives.first else { throw ArchiveError.badResponse }
        let start = part.words?.first?.start ?? 0
        return [ArchivePassage(text: part.transcript, offset: start,
                               duration: (part.words?.last?.end ?? chunk.duration) - start)]
    }

    static func result(_ data: Data, source: AudioSourceType) throws -> RecognizerResult? {
        struct Event: Decodable {
            let type: String
            let is_final: Bool?
            let channel: Channel?
            let start, duration: Double?
        }
        let event = try JSONDecoder().decode(Event.self, from: data)
        if event.type == "Error" { throw ArchiveError.badResponse }
        guard event.type == "Results", let final = event.is_final,
              let part = event.channel?.alternatives.first else { return nil }
        let start = part.words?.first?.start ?? event.start
        let length = part.words?.last.map { $0.end - (start ?? 0) } ?? event.duration
        return RecognizerResult(text: part.transcript, isFinal: final, source: source,
                                audioStartSeconds: start, audioDurationSeconds: length)
    }

    func makeRecognizer(locale: Locale, format: AVAudioFormat, source: AudioSourceType)
        async throws -> SpeechRecognizerHandle {
        let req = try request(locale: locale, rate: format.sampleRate)
        let client = session()
        return Streaming(client: client, socket: client.webSocketTask(with: req), source: source)
    }

    private struct Streaming: SpeechRecognizerHandle {
        let client: URLSession
        let socket: URLSessionWebSocketTask
        let source: AudioSourceType

        func transcribe(buffers: AsyncStream<AVAudioPCMBuffer>) -> AsyncThrowingStream<RecognizerResult, Error> {
            let (stream, continuation) = AsyncThrowingStream<RecognizerResult, Error>.makeStream()
            // AVAudioPCMBuffer is non-Sendable. Transfer this stream to
            // exactly one task, consuming each owned buffer only once.
            struct Input: @unchecked Sendable { let buffers: AsyncStream<AVAudioPCMBuffer> }
            let input = Input(buffers: buffers)
            socket.resume()
            let task = Task {
                defer { client.invalidateAndCancel() }
                do {
                    try await withThrowingTaskGroup(of: Void.self) { group in
                        group.addTask {
                            for await buffer in input.buffers {
                                try Task.checkCancellation()
                                let pcm = RecordingEngine.monoSamples(buffer).map {
                                    Int16(max(-1, min(1, $0)) * 32767).littleEndian
                                }
                                try await socket.send(.data(pcm.withUnsafeBytes { Data($0) }))
                            }
                            try await socket.send(.string(#"{"type":"CloseStream"}"#))
                            // Continue receiving tail finals until server EOF,
                            // with a deadline if the connection stalls.
                            try await Task.sleep(for: .milliseconds(1500))
                        }
                        group.addTask {
                            while !Task.isCancelled {
                                let data: Data
                                switch try await socket.receive() {
                                case .string(let text): data = Data(text.utf8)
                                case .data(let binary): data = binary
                                @unknown default: continue
                                }
                                if let result = try Deepgram.result(data, source: source) {
                                    continuation.yield(result)
                                }
                            }
                        }
                        defer { socket.cancel(); group.cancelAll() }
                        try await group.next()
                    }
                    continuation.finish()
                } catch { continuation.finish(throwing: error) }
            }
            continuation.onTermination = { _ in task.cancel(); socket.cancel() }
            return stream
        }

        func stop() async {
            // The producer has already finished its input on a graceful
            // stop. Cancellation during a restart closes the socket via
            // onTermination. Bound both paths if a send is stuck.
            Task {
                try? await Task.sleep(for: .seconds(2))
                client.invalidateAndCancel()
            }
        }
    }
}
