import Foundation

extension RecordingEngine {
    func cancelPendingDedup() {
        for task in pendingDedupTriggers.values { task.cancel() }
        pendingDedupTriggers.removeAll()
    }

    // MARK: - Dedup-Trigger Debounce

    /// Schedule (or reset) the trailing-edge debounce timer for a session's
    /// dedup pass. A new trigger replaces any prior pending task — the new
    /// one sleeps for `dedupTriggerDebounce`, then runs the pass. If the
    /// engine has no `dedupCoordinator` (test default), this is a no-op.
    func scheduleDedupTrigger(sessionId: UUID) {
        guard let coordinator = dedupCoordinator else { return }
        // Cancel the prior pending task — its sleep will throw and the
        // task returns without invoking the coordinator.
        pendingDedupTriggers[sessionId]?.cancel()
        let debounce = dedupTriggerDebounce
        // #80: while systemAudio capture is live, the sys counterpart of a
        // mic segment may still be queued behind a transcription backlog.
        // Tell the pass to hold those back rather than judging them against
        // a sys side that hasn't been written yet and burning the cursor.
        let holdForSystemAudio = isSystemAudioEnabled
        let task: Task<Void, Never> = Task { [weak self] in
            do {
                try await Task.sleep(for: debounce)
            } catch {
                return
            }
            guard let self else { return }
            await self.clearPendingDedupTrigger(sessionId: sessionId)
            // The coordinator owns its own reentrance — multiple cross-session
            // passes can run in parallel; same-session collapse is the
            // coordinator's responsibility.
            let outcome = await coordinator.runPass(
                sessionId: sessionId,
                holdForSystemAudio: holdForSystemAudio
            )
            await self.emitDuplicateMarkedEvents(sessionId: sessionId, pairs: outcome.markedPairs)
        }
        pendingDedupTriggers[sessionId] = task
    }

    /// Clear the entry for a session's pending trigger. Called by the
    /// debounce task itself after it fires (so a fresh trigger arriving
    /// AFTER the pass starts schedules a new task rather than racing).
    private func clearPendingDedupTrigger(sessionId: UUID) {
        pendingDedupTriggers[sessionId] = nil
    }

    /// Emit one `EngineEvent.duplicateMarked` per `MarkedPair` returned by
    /// a dedup pass. Called from both the debounced trigger path and the
    /// synchronous close-path `dedupAndMaybePrune`. Per-mark cadence (R3
    /// in the brainstorm) — the TUI marks one entry per event.
    private func emitDuplicateMarkedEvents(sessionId: UUID, pairs: [MarkedPair]) async {
        for pair in pairs {
            await emit(.duplicateMarked(
                sessionId: sessionId,
                micSequence: pair.micSequence,
                sysSequence: pair.sysSequence,
                method: pair.method
            ))
        }
    }

    // MARK: - Empty-Session Prune

    /// Run a synchronous dedup pass for the just-closed session, then ask
    /// the repository to prune it if it meets any empty-session criterion.
    /// Sequencing matters: dedup-then-prune ensures the pruner's
    /// "non-duplicate text length" check sees the post-dedup truth (mic
    /// segments newly marked as duplicates of sys segments don't count
    /// toward the threshold). Failures in either step are logged via the
    /// `.error` event channel as transient — pruning is best-effort.
    ///
    /// Cancels any pending debounced dedup trigger for this session: that
    /// debounced pass would otherwise run AFTER the synchronous pass +
    /// prune, possibly against a deleted session. Cancelling here is the
    /// cleanest way to avoid that wasted pass and the matching FK-check
    /// inside the dedup repo calls.
    func dedupAndMaybePrune(sessionId: UUID, minimumDuration: TimeInterval? = nil) async {
        let minimum = minimumDuration ?? emptySessionMinDurationSeconds
        // 1. Cancel any in-flight debounced trigger for this session.
        pendingDedupTriggers[sessionId]?.cancel()
        pendingDedupTriggers[sessionId] = nil

        // 2. Synchronous dedup pass first (so the pruner's non-dup-text
        //    check is meaningful). The coordinator owns its own
        //    reentrance — if a pass is already running it returns
        //    `.empty` and we move on. Borderline by design: a concurrent
        //    pass might still be writing duplicates as we read counts;
        //    the pruner's threshold is conservative enough that this
        //    doesn't change outcomes in practice.
        //
        //    This is the terminal pass for the session, so it runs with the
        //    #80 hold OFF: no further systemAudio segments are coming, and
        //    anything the live passes deferred waiting for a lagging sys
        //    worker has to be judged now or stay behind the cursor forever.
        if let coordinator = dedupCoordinator {
            let outcome = await coordinator.runPass(sessionId: sessionId, holdForSystemAudio: false)
            await emitDuplicateMarkedEvents(sessionId: sessionId, pairs: outcome.markedPairs)
        }

        // Only evaluate the opt-in duration rule for the session being closed.
        // A bulk maintenance pass must never apply it to historical recordings.
        if let archive {
            do {
                if try await archive.removeShortSession(sessionId, minimum: minimum) {
                    return
                }
            } catch {
                await emit(.error("Could not apply minimum recording duration: \(error)", isTransient: true))
            }
        }
        onSessionClosed(sessionId, false)
        guard archive == nil else { return }

        // Pruner is "disabled" sentinel: both thresholds at 0 means tests
        // (or a config that wants the pruner off) skip the delete entirely.
        // The "non_dup_count == 0" criterion would otherwise still trigger
        // even with `minChars: 0` because zero-segment sessions are always
        // empty by count.
        guard emptySessionMinChars > 0 || minimum > 0 else {
            return
        }

        // 3. Pruner. Tolerates already-deleted sessions (returns false).
        do {
            _ = try await repository.maybeDeleteIfEmpty(
                sessionId: sessionId,
                minChars: emptySessionMinChars,
                minDurationSeconds: minimum
            )
        } catch {
            await emit(.error(
                "Empty-session pruner failed for session \(sessionId): \(error.localizedDescription)",
                isTransient: true
            ))
        }
    }
}
