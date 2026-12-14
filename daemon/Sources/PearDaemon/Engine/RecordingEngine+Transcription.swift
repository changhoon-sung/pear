import Foundation

extension RecordingEngine {
    func handleRecognizerResult(_ result: RecognizerResult, offset: TimeInterval) async {
        await waitForSplit()
        guard let session = currentSession else { return }
        guard result.isFinal, !result.text.isEmpty else {
            await emit(.partialText(result.isFinal ? "" : result.text, result.source))
            return
        }

        let timing = timeline.timing(for: result, offset: offset)
        let sessionId = routedSession(for: timing.capturedAt, current: session.id)
        let segment = makeSegment(result, timing: timing, sessionId: sessionId)

        // SQLite assigns sequence numbers in commit order. The MCP cursor
        // must never advance past a result that has yet to commit.
        let persisted: StoredSegment
        do {
            persisted = try await repository.appendSegment(segment)
        } catch {
            await emit(.error("Failed to save segment: \(error)", isTransient: true))
            return
        }

        // The session can change while the insert is suspended.
        if sessionId == currentSession?.id {
            segmentCount = persisted.sequenceNumber
        } else if persisted.sequenceNumber == 1 && sessionBoundaries.contains(where: { $0.previousSession == sessionId }) {
            // The session had no text at the split. It can now receive a title.
            onSessionClosed(sessionId, true)
        }
        await emit(.segmentFinalized(persisted))
        scheduleDedupTrigger(sessionId: sessionId)
        await recordRecoveryProgress(for: result.source)
    }

    private func makeSegment(
        _ result: RecognizerResult, timing: TranscriptionTimeline.Timing, sessionId: UUID
    ) -> StoredSegment {
        let marker: String?
        let micPeakDb: Double?
        switch result.source {
        case .microphone:
            marker = micRecovery.takeMarker()
            micPeakDb = Self.linearPeakToDbFS(currentMicSegmentPeak)
            currentMicSegmentPeak = 0
        case .systemAudio:
            marker = sysRecovery.takeMarker()
            micPeakDb = nil
        }
        return StoredSegment(
            sessionId: sessionId,
            text: result.text,
            startedAt: result.timestamp,
            endedAt: Date(),
            capturedAt: timing.capturedAt,
            confidence: result.confidence,
            sequenceNumber: StoredSegment.unassignedSequence,
            source: result.source,
            healMarker: marker,
            micPeakDb: micPeakDb,
            audioStart: timing.audioStart,
            audioEnd: timing.audioEnd
        )
    }

    // MARK: - Layer A availability gate (#62)

    /// Confirm microphone access, prompting the user if TCC has never asked.
    ///
    /// `checkPermissions()` reports not-granted for both "denied" and
    /// "undetermined", and a fresh install is always undetermined — the
    /// engine has to call `requestMicrophoneAccess()` (which shows the TCC
    /// prompt) or the user is never asked at all and every start fails.
    /// When access was previously denied the request returns the recorded
    /// answer immediately without prompting, so denied stays a fast,
    /// user-resolvable `.error` (System Settings → Privacy → Microphone).
    func ensureMicrophonePermission() async throws {
        let permissions = await permissionService.checkPermissions()
        if permissions.allGranted { return }
        if await permissionService.requestMicrophoneAccess() { return }
        await setStatus(.error)
        lastSurrenderWasPermission = true
        let message = permissions.errorMessage ?? "Permissions denied"
        await emit(.error(message, isTransient: false))
        throw RecordingEngineError.permissionDenied(message)
    }

    /// Confirm on-device transcription can run for `locale` and that its model
    /// asset is installed, before any pipeline bring-up. Surfaces the lifecycle
    /// over `model_status` events so the TUI can show "preparing model" and,
    /// on a blocking condition, an explicit "unavailable" state instead of a
    /// crash-looping recognizer.
    ///
    /// Idempotent across bring-ups: once Layer A is confirmed ready, internal
    /// pipeline restarts skip the gate (no repeated "preparing" flicker).
    ///
    /// - Throws: `RecordingEngineError.transcriptionUnavailable` when the gate
    ///   reports the machine/locale can't transcribe. Status is set to
    ///   `.unsupported` first so callers that catch the throw leave the daemon
    ///   in the explicit terminal-but-alive state, not `.error`.
    func ensureTranscriptionAvailable(locale: Locale, switchingTo model: RecognitionModel? = nil) async throws {
        if (model ?? recognitionModel) == .nova3 {
            await emitModelStatus(.transcription, .ready)
            return
        }
        let key = locale.identifier
        if preparedLocales.contains(key) {
            // Switching back after another locale failed must clear its banner.
            if lastTranscriptionReadiness != .ready {
                await emitModelStatus(.transcription, .ready)
            }
            return
        }
        await emitModelStatus(.transcription, .preparing)
        switch await transcriptionGate.prepare(locale: locale) {
        case .ready:
            preparedLocales.insert(key)
            await emitModelStatus(.transcription, .ready)
        case .unavailable(let reason):
            if model != nil {
                // The current recognizer is still serving the live session.
                await emitModelStatus(.transcription, .ready)
                throw RecordingEngineError.transcriptionUnavailable(reason)
            }
            await emitModelStatus(.transcription, .unavailable(reason: reason))
            await setStatus(.unsupported)
            await emit(.error(
                "On-device transcription unavailable: \(reason)",
                isTransient: false
            ))
            throw RecordingEngineError.transcriptionUnavailable(reason)
        }
    }

    /// Emit a `model_status` event and remember it as the pipeline's last-known
    /// readiness (#62), so `currentModelReadiness()` can replay it to clients
    /// that subscribe after the event was first broadcast.
    func emitModelStatus(_ component: ModelComponent, _ readiness: ModelReadiness) async {
        switch component {
        case .transcription: lastTranscriptionReadiness = readiness
        case .diarization: lastDiarizationReadiness = readiness
        }
        await emit(.modelStatus(component, readiness))
    }

    /// Current readiness of each pipeline that has reported at least once, in a
    /// stable order (transcription first). Used by the dispatcher to replay
    /// model status to a freshly-subscribed client (#62) so late connectors —
    /// notably a TUI attaching to an already-`.unsupported` daemon — see the
    /// real state instead of nothing.
    public func currentModelReadiness() -> [(ModelComponent, ModelReadiness)] {
        var out: [(ModelComponent, ModelReadiness)] = []
        if let t = lastTranscriptionReadiness { out.append((.transcription, t)) }
        if let d = lastDiarizationReadiness { out.append((.diarization, d)) }
        return out
    }
}
