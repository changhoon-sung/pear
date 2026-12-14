import AVFoundation
import ArgumentParser
import Foundation
import Speech

extension RecognitionModel: ExpressibleByArgument {}

struct ArchiveCommand: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "archive",
        abstract: "Show session audio in Finder, play a passage, transcribe again, or delete a session.")

    enum Action: String, ExpressibleByArgument { case reveal, play, transcribe, delete }
    @Argument var action: Action
    @Argument(help: "Passage UUID for play, session UUID otherwise.") var id: String
    @Option(help: "Use local speech, or explicitly send the selected session to Deepgram with nova-3.")
    var model: RecognitionModel = .local
    @Option var dbPath: String?
    @Flag(help: "Confirm permanent deletion of this session and its audio.") var confirmDelete = false

    func run() throws {
        guard let uuid = UUID(uuidString: id) else { throw ArchiveError.invalidSelection }
        if action == .delete && !confirmDelete { throw ValidationError("Deletion requires --confirm-delete") }
        let url = dbPath.map { URL(fileURLWithPath: $0) } ?? DaemonPaths.databaseURL
        guard FileManager.default.fileExists(atPath: url.path) else { throw ArchiveError.noAudio }
        let archive = AudioArchive(queue: try DatabaseConfiguration.makeQueue(at: url))
        let (operation, selected) = (action, model)
        Task { @MainActor in
            do {
                switch operation {
                case .delete:
                    try await archive.delete(session: uuid)
                    print("Session and audio deleted.")
                case .reveal:
                    let file = try await archive.recording(session: uuid)
                    // This short-lived helper exits immediately after the command.
                    // Wait for macOS to handle the reveal request before exiting.
                    let reveal = Process()
                    reveal.executableURL = URL(fileURLWithPath: "/usr/bin/open")
                    reveal.arguments = ["-R", file.path]
                    try reveal.run()
                    reveal.waitUntilExit()
                    guard reveal.terminationStatus == 0 else {
                        throw ValidationError("Could not show the recording in Finder.")
                    }
                    print("Showing saved audio in Finder.")
                case .play:
                    for clip in try await archive.clips(for: uuid) {
                        let player = try AVAudioPlayer(data: clip.audio)
                        player.currentTime = clip.offset
                        guard player.play() else { throw ArchiveError.playback }
                        try await Task.sleep(for: .seconds(clip.duration))
                        player.stop()
                    }
                case .transcribe:
                    let count = try await archive.transcribe(session: uuid, model: selected) { chunk, locale, model in
                        switch model {
                        case .local: return try await Self.local(chunk.audio, locale: locale)
                        case .nova3: return try await Deepgram().transcribe(chunk, locale: locale)
                        }
                    }
                    print("Saved \(count) passages with \(selected.rawValue). Originals retained.")
                }
                Foundation.exit(0)
            } catch {
                FileHandle.standardError.write(Data((error.localizedDescription + "\n").utf8))
                Foundation.exit(1)
            }
        }
        dispatchMain()
    }

    @MainActor private static func local(_ data: Data, locale: Locale) async throws -> [ArchivePassage] {
        let url = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".m4a")
        defer { try? FileManager.default.removeItem(at: url) }
        try data.write(to: url)
        let file = try AVAudioFile(forReading: url)
        let module = SpeechTranscriber(locale: locale, transcriptionOptions: [], reportingOptions: [], attributeOptions: [])
        let analyzer = SpeechAnalyzer(modules: [module])
        // AAC files keep each source's native rate. Decode and use the
        // same format converter as live capture before asking for finals.
        guard let format = await SpeechAnalyzer.bestAvailableAudioFormat(compatibleWith: [module])
        else { throw AnalyzerAudioFeeder.ConversionError.unavailable }
        let (buffers, input) = AsyncStream<AVAudioPCMBuffer>.makeStream()
        while file.framePosition < file.length {
            guard let pcm = AVAudioPCMBuffer(pcmFormat: file.processingFormat, frameCapacity: 4096) else {
                throw AnalyzerAudioFeeder.ConversionError.allocationFailed
            }
            try file.read(into: pcm)
            guard pcm.frameLength > 0 else { break }
            input.yield(pcm)
        }
        input.finish()
        let (sequence, output) = AsyncStream<AnalyzerInput>.makeStream()
        try await AnalyzerAudioFeeder.feed(buffers, inputFormat: file.processingFormat,
                                          analyzerFormat: format, into: output)
        guard let last = try await analyzer.analyzeSequence(sequence) else { return [] }
        try await analyzer.finalizeAndFinish(through: last)
        var passages: [ArchivePassage] = []
        for try await result in module.results where result.isFinal {
            passages.append(ArchivePassage(text: String(result.text.characters),
                offset: result.range.start.seconds, duration: result.range.duration.seconds))
        }
        return passages
    }
}
