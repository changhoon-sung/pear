import Foundation

/// A source keeps the same model and tier across scheduler restarts.
struct DiarizationInput: Sendable {
    let source: AudioSourceType
    let service: any DiarizationService
    let ring = AudioRingBuffer()
    let tier = DiarizationTierController()

    func scheduler(registry: SpeakerRegistry) -> DiarizationScheduler {
        DiarizationScheduler(
            ringBuffer: ring, diarizer: service, registry: registry,
            sourceTag: source.rawValue,
            modelProvider: { [tier] in await tier.currentModel() }
        )
    }
}

extension RecordingEngine {
    // MARK: - Diarization pipeline (#61 wiring)

    /// Download (cached) FluidAudio models for both tier diarizers in parallel.
    /// Until this returns successfully, the tick is a no-op and recording
    /// continues without speaker labels. Idempotent — safe to call repeatedly.
    ///
    /// Surfaces lifecycle over `model_status` events (#62): `.preparing` while
    /// downloading, `.ready` on success, `.unavailable(reason:)` on failure. On
    /// failure the transcript keeps working — speaker labels just never appear —
    /// so this is a soft, non-fatal degrade (the event is also mirrored as a
    /// transient `.error` for older clients).
    public func prepareDiarization() async {
        guard !diarizationModelsReady else { return }
        await emitModelStatus(.diarization, .preparing)

        // #93: bracket the fetch on the console. FluidAudio mirrors its retry
        // warnings to stdout in release builds, so on a first run — or after a
        // cache invalidation — the operator sees ~60s of bare `[WARN] ...
        // (empty file); refusing to cache it. Retrying` with nothing saying
        // what is happening. It reads like a broken install and invites a
        // rollback of a release that is fine. These two lines turn the same
        // sequence into a story with a beginning and an end.
        let startedAt = Date()
        // Wording is capability-neutral on purpose: `prepareDiarization` runs
        // regardless of whether capture actually started, so a paused daemon
        // or a failed auto-start would otherwise be told that recording and
        // transcription are proceeding when nothing is running.
        DaemonConsole.log(
            .info,
            "Preparing diarization models. A first run downloads them (~277MB) and "
                + "retries transient failures — FluidAudio download warnings below are "
                + "expected and self-healing. This does not block recording or "
                + "transcription."
        )

        do {
            try await withThrowingTaskGroup(of: Void.self) { group in
                group.addTask { try await self.microphoneSpeakers.service.prepareModels() }
                group.addTask { try await self.systemSpeakers.service.prepareModels() }

                try await group.waitForAll()
            }
            diarizationModelsReady = true
            let elapsed = String(format: "%.1f", Date().timeIntervalSince(startedAt))
            DaemonConsole.log(
                .info,
                "Diarization models ready after \(elapsed)s. Speaker labelling is available "
                    + "for segments recorded from here on."
            )
            await emitModelStatus(.diarization, .ready)
        } catch {
            let elapsed = String(format: "%.1f", Date().timeIntervalSince(startedAt))
            DaemonConsole.log(
                .error,
                "Diarization models unavailable after \(elapsed)s: \(error.localizedDescription). "
                    + "Speaker labelling will be unavailable; nothing else about recording or "
                    + "transcription is affected."
            )
            await emitModelStatus(
                .diarization,
                .unavailable(reason: error.localizedDescription)
            )
            await emit(.error(
                "Diarization models failed to load: \(error.localizedDescription)",
                isTransient: true
            ))
        }
    }

    /// Build per-source schedulers and start the 10 Hz drain task. Called from
    /// `bringUpPipelines` on every bring-up. The schedulers are rebuilt each
    /// time so their cursor restarts at 0 alongside the ring buffers (which
    /// reset together); the diarizer instances persist so within-source
    /// speaker identity carries across pipeline restarts. The tick task is
    /// idempotent — only created on first bring-up.
    func startDiarizationScheduler() {
        micDiarizationScheduler = microphoneSpeakers.scheduler(registry: speakerRegistry)
        sysDiarizationScheduler = systemSpeakers.scheduler(registry: speakerRegistry)

        if diarizationTickTask == nil {
            diarizationTickTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .milliseconds(100))
                    await self?.tickDiarization()
                }
            }
        }
    }

    /// One drain iteration. Skipped entirely until models are ready so the
    /// scheduler doesn't attempt to call into an uninitialised diarizer.
    private func tickDiarization() async {
        guard diarizationModelsReady else { return }
        if let micScheduler = micDiarizationScheduler {
            for result in await micScheduler.processReadyWindows() {
                await applyDiarizationResult(result, isMic: true)
            }
        }
        if let sysScheduler = sysDiarizationScheduler {
            for result in await sysScheduler.processReadyWindows() {
                await applyDiarizationResult(result, isMic: false)
            }
        }
    }

    /// Apply a closed window's diarization result to the session's stored
    /// segments: run the timestamp merge, propagate the dedup-gate inheritance,
    /// persist any new/changed labels via `updateSpeaker`, and emit a
    /// `speakerLabel` event so live clients can update without re-fetching from
    /// the DB. Also feeds the tier controller the distinct-speaker count for its
    /// escalation decision.
    ///
    /// Bug 4 fix: the merge now sources its candidate segments from the DB
    /// (`repository.segments(for:)`) rather than only the in-memory
    /// `recent…Segments` snapshot. A transcript segment whose audio falls in
    /// this window but which finalized *after* the window's diarization tick
    /// (e.g. a 40–44s segment that lands just past the 45s boundary) was absent
    /// from the in-memory snapshot at assign time and — because the *next*
    /// window [45,90) has no temporal overlap with it — never got revisited,
    /// leaving `speaker_id` permanently NULL. Re-querying stored segments per
    /// window and re-assigning any not-yet-labeled segment that overlaps the
    /// window range backfills these late finalizers. Idempotent: a segment
    /// already carrying the same speaker is neither re-written nor re-emitted.
    ///
    /// Bug 2 fix: duplicates (`duplicateOf != nil`) are never diarized directly
    /// (the §9 dedup gate); they inherit the canonical segment's speaker via
    /// `SpeakerLabelMerger.inheritedLabels`. That inheritance was never wired,
    /// so duplicate rows kept a NULL `speaker_id`. We now build the canonical
    /// speaker map from both this window's fresh assignments AND any
    /// already-persisted canonical labels, then propagate to the duplicates.
    func applyDiarizationResult(_ result: DiarizationWindowResult, isMic: Bool) async {
        let distinct = Set(result.segments.map(\.speaker.raw)).count
        let input = isMic ? microphoneSpeakers : systemSpeakers
        await input.tier.observe(speakerCount: distinct)
        let source = input.source

        // Manual splits keep the same audio clock and scheduler. A window can
        // contain segments on either side of more than one session boundary.
        await waitForSplit()
        guard let sessionId = currentSession?.id else { return }
        let ids = sessionBoundaries.map { $0.previousSession } + [sessionId]
        var stored: [StoredSegment] = []
        do {
            for id in ids {
                let segments = try await repository.segments(for: id)
                stored.append(contentsOf: segments.filter { $0.source == source })
            }
        } catch {
            await emit(.error(
                "Failed to load segments for diarization merge: \(error.localizedDescription)",
                isTransient: true
            ))
            return
        }

        // Canonical (non-duplicate) assignments by max temporal overlap.
        let assignments = SpeakerLabelMerger.assign(window: result, segments: stored)

        // Bug 2: canonical map = this window's assignments unioned with any
        // canonical label already persisted in a prior window. A duplicate may
        // point at a canonical that was labeled earlier, so the persisted
        // labels matter, not just the current batch.
        var canonicalSpeaker = assignments
        for segment in stored where segment.duplicateOf == nil {
            if let existing = segment.speakerId, canonicalSpeaker[segment.id] == nil {
                canonicalSpeaker[segment.id] = existing
            }
        }

        let duplicates = stored.filter { $0.duplicateOf != nil }
        let inherited = SpeakerLabelMerger.inheritedLabels(
            duplicates: duplicates,
            canonicalSpeaker: canonicalSpeaker
        )

        // Persist canonical + inherited labels. Skip no-op writes/events where
        // the segment already carries the target speaker (idempotent re-merge).
        let segmentsById = Dictionary(uniqueKeysWithValues: stored.map { ($0.id, $0) })
        for (segmentId, speakerUUID) in assignments.merging(inherited, uniquingKeysWith: { lhs, _ in lhs }) {
            guard let segment = segmentsById[segmentId] else { continue }
            if segment.speakerId == speakerUUID { continue }
            do {
                try await repository.updateSpeaker(
                    segmentId: segmentId,
                    speakerId: speakerUUID
                )
                await emit(.speakerLabel(
                    sessionId: segment.sessionId,
                    sequenceNumber: segment.sequenceNumber,
                    speakerId: speakerUUID
                ))
            } catch {
                await emit(.error(
                    "Failed to persist speaker label: \(error.localizedDescription)",
                    isTransient: true
                ))
            }
        }
    }

    /// A window of buffered audio for one source, on the frame-counted capture
    /// clock. Consumed by the rolling-window diarization scheduler (#58).
    func diarizationWindow(
        isMic: Bool,
        from: TimeInterval,
        to: TimeInterval
    ) async -> [PCMChunk] {
        await (isMic ? microphoneSpeakers.ring : systemSpeakers.ring).window(from: from, to: to)
    }
}
