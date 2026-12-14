import AVFoundation
import Foundation

extension RecordingEngine {
    // MARK: - Level Metering

    /// Wrap a buffer stream to compute peak levels as buffers pass through.
    /// Returns a new AsyncStream that yields the same buffers.
    func tappedStream(
        _ source: AsyncStream<AVAudioPCMBuffer>,
        format: AVAudioFormat, isMic: Bool, priorDuration: TimeInterval = 0, anchor: Date = Date()
    ) -> AsyncStream<AVAudioPCMBuffer> {
        struct Box: @unchecked Sendable {
            let source: AsyncStream<AVAudioPCMBuffer>
            let ringBuffer: AudioRingBuffer
        }
        // #84: bound the queue between capture and the recognizer. Left
        // unbounded, a transcription backlog grows forever and never drains
        // while audio keeps arriving. `.bufferingNewest` discards the OLDEST
        // buffers first, which is the right end to lose for a live listener:
        // freshness beats completeness once you are minutes behind.
        //
        // `0` keeps the stream unbounded — the historical behavior, and the
        // right default for archival recording.
        let capacity = max(1, Int((audioBacklogCapSeconds / Self.nominalBufferSeconds).rounded()))
        let feed = RecognitionFeed(format: format,
            policy: audioBacklogCapSeconds > 0 ? .bufferingNewest(capacity) : .unbounded)
        let kind: AudioSourceType = isMic ? .microphone : .systemAudio
        timeline.start(kind, at: anchor, priorDuration: priorDuration)
        recognitionFeeds[kind] = feed
        let stream = feed.nextInput().stream
        let box = Box(source: source, ringBuffer: isMic ? microphoneSpeakers.ring : systemSpeakers.ring)

        let archive = self.archive
        let task = Task.detached { [weak self] in
            let track = UUID()
            var block: AudioArchive.Block?
            var offset = 0.0
            var pending: Task<Void, Never>?
            for await buffer in box.source {
                let peak = RecordingEngine.peakLevel(buffer)
                // Copy mono samples for diarization before handing the buffer
                // downstream, so we never read it concurrently with the
                // transcriber feed.
                let samples = RecordingEngine.monoSamples(buffer)
                let sampleRate = buffer.format.sampleRate
                if isMic {
                    await self?.updateMicLevel(peak)
                } else {
                    await self?.updateSystemLevel(peak)
                }
                let seconds = feed.send(buffer)
                if seconds > 0 {
                    await self?.recordAudioShed(seconds: seconds, isMic: isMic)
                }
                // Append after yielding so diarization buffering never adds
                // latency to the live transcript. The ring buffer is its own
                // actor — this does not touch RecordingEngine's isolation.
                await box.ringBuffer.append(samples: samples, sampleRate: sampleRate)
                let capturedAt = anchor.addingTimeInterval(offset)
                guard let archive, let sessionId = await self?.sessionForAudio(at: capturedAt) else { continue }
                if let prior = block, prior.session != sessionId || prior.rate != sampleRate ||
                    prior.duration >= AudioArchive.chunkSeconds {
                    // Encoding + SQLite I/O run off the recognizer path. Bound
                    // the backlog to one pending write per source.
                    await pending?.value
                    pending = Task { [weak self] in
                        await self?.saveAudio(prior, to: archive)
                    }
                    block = nil
                }
                if block == nil {
                    block = AudioArchive.Block(session: sessionId, source: kind, track: track,
                        start: capturedAt.timeIntervalSince1970, rate: sampleRate)
                }
                block?.samples.append(contentsOf: samples)
                offset += Double(samples.count) / sampleRate
            }
            feed.finish()
            await pending?.value
            if let archive, let block {
                await self?.saveAudio(block, to: archive)
            }
        }
        captureTasks[kind] = task
        return stream
    }

    private func saveAudio(_ block: AudioArchive.Block, to archive: AudioArchive) async {
        do {
            try await archive.save(block)
        } catch {
            await emit(.error("Audio archive failed (\(block.source.rawValue)): \(error.localizedDescription)",
                              isTransient: false))
        }
    }

    /// Downmix a float PCM buffer to a single mono channel as a value-type
    /// sample array for the diarization ring buffer. Empty for a non-float /
    /// empty buffer.
    ///
    /// Bug 3 fix: system audio is captured 2-channel, so the previous
    /// channel-0-only extraction discarded the entire right channel —
    /// potentially half the speech energy — before diarization ever saw it.
    /// We now average across ALL channels (channelCount divisor) so a stereo
    /// source contributes both channels. The 1-channel case is a pass-through
    /// (average of one channel == that channel) and stays allocation-cheap.
    static func monoSamples(_ buffer: AVAudioPCMBuffer) -> [Float] {
        guard let floatChannelData = buffer.floatChannelData else { return [] }
        let frameLength = Int(buffer.frameLength)
        guard frameLength > 0 else { return [] }

        let channelCount = Int(buffer.format.channelCount)
        guard channelCount > 1 else {
            // Single channel: direct copy, no averaging needed.
            return Array(UnsafeBufferPointer(start: floatChannelData[0], count: frameLength))
        }

        let scale = 1.0 / Float(channelCount)
        var mono = [Float](repeating: 0, count: frameLength)
        for channel in 0..<channelCount {
            let data = floatChannelData[channel]
            for frame in 0..<frameLength {
                mono[frame] += data[frame] * scale
            }
        }
        return mono
    }

    private func updateMicLevel(_ peak: Float) {
        pendingMicLevel = max(pendingMicLevel, peak)
        // U11: track the peak across the *current in-flight mic segment*
        // for the dedup audio-level guard. Snapshotted + reset on segment
        // finalize.
        currentMicSegmentPeak = max(currentMicSegmentPeak, peak)
    }

    private func updateSystemLevel(_ peak: Float) {
        pendingSystemLevel = max(pendingSystemLevel, peak)
    }

    /// Start a 10Hz throttle task that emits audioLevel events.
    func startLevelThrottle() {
        guard levelThrottleTask == nil else { return }
        levelThrottleTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .milliseconds(100))
                await self?.emitAndResetLevels()
            }
        }
    }

    private func emitAndResetLevels() async {
        let micPeak = pendingMicLevel
        await emit(.audioLevel(mic: micPeak, system: pendingSystemLevel))
        pendingMicLevel = 0
        pendingSystemLevel = 0

        // #104: only meaningful while a mic pipeline is actually up and
        // the session is running. During recovery or a rebuild the
        // absence of audio is expected and already reported.
        guard micStopClosure != nil, status == .recording else { return }
        if let silentSeconds = micSilenceWatchdog.observe(peak: micPeak) {
            await emit(.audioSilent(seconds: silentSeconds, source: .microphone))
        }
    }

    /// Compute peak amplitude from a buffer.
    private static func peakLevel(_ buffer: AVAudioPCMBuffer) -> Float {
        guard let channelData = buffer.floatChannelData?[0] else { return 0 }
        let frameLength = Int(buffer.frameLength)
        var peak: Float = 0
        for i in 0..<frameLength {
            let sample = abs(channelData[i])
            if sample > peak { peak = sample }
        }
        return peak
    }

    /// Convert a linear-PCM peak (0.0–1.0) to dBFS for the U11 dedup
    /// audio-level guard. Floors at -90 dBFS for silence to avoid
    /// `log10(0) = -inf`. Anything at or above 1.0 (clipping) reports as
    /// 0 dBFS.
    static func linearPeakToDbFS(_ peak: Float) -> Double {
        let p = Double(peak)
        guard p > 0 else { return -90.0 }
        let db = 20.0 * log10(min(p, 1.0))
        return max(-90.0, db)
    }

    /// Account for audio discarded by the bounded capture queue (#84).
    ///
    /// Shedding arrives one buffer at a time — a sustained backlog drops
    /// dozens per second — so this accumulates and reports per *burst* rather
    /// than per buffer, on a short trailing debounce. Emitting per buffer
    /// would replace one kind of log flood with another, and "we dropped
    /// 0.1s" thirty times is less useful than "we dropped 3.0s".
    ///
    /// The running total is also stamped onto the next segment from that
    /// source as `shed:<seconds>s`, so the discontinuity survives in the
    /// transcript instead of the audio being silently absent.
    private func recordAudioShed(seconds: Double, isMic: Bool) async {
        let source: AudioSourceType = isMic ? .microphone : .systemAudio
        pendingShedSeconds[source, default: 0] += seconds
        timeline.recordShed(seconds, from: source)

        // Bounded-latency window, NOT a trailing debounce. Under the failure
        // this exists for — continuous capture with the recognizer slower than
        // real time — buffers drop many times a second, so a debounce that
        // rescheduled on every drop would be cancelled and replaced forever
        // and never report at all: silent, unbounded audio loss.
        //
        // Instead the first drop of a burst opens a one-second window and
        // subsequent drops just accumulate into it, so a sustained shed
        // reports once per second for as long as it lasts.
        guard shedReportTasks[source] == nil else { return }
        shedReportTasks[source] = Task { [weak self] in
            do {
                try await Task.sleep(for: .seconds(1))
            } catch {
                return
            }
            await self?.flushAudioShed(source: source)
        }
    }

    /// Emit the accumulated shed total for a source and arm the heal marker.
    private func flushAudioShed(source: AudioSourceType) async {
        guard let total = pendingShedSeconds[source], total > 0 else { return }
        pendingShedSeconds[source] = 0
        shedReportTasks[source] = nil

        let rounded = (total * 10).rounded() / 10
        let marker = "shed:\(rounded)s"
        switch source {
        case .microphone: micRecovery.markShed(marker)
        case .systemAudio: sysRecovery.markShed(marker)
        }

        // One emission only. `EventBroadcaster` already maps `.audioShed` onto
        // the transient-error wire channel, so also emitting `.error` here
        // would put two warnings on the wire for the same dropped span — which
        // is precisely the coalescing this function exists to provide.
        await emit(.audioShed(seconds: rounded, source: source))
    }

    /// A pending report from a stopped session must never mark its successor.
    func resetShedReporting() {
        for task in shedReportTasks.values { task.cancel() }
        shedReportTasks.removeAll()
        pendingShedSeconds.removeAll()
        timeline = TranscriptionTimeline()
    }
}
