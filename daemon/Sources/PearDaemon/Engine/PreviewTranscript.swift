import Foundation

/// One instance per source and analyzer lifetime. Only the accurate stream
/// can emit a final. The fast recognizer's own finals are still provisional.
struct PreviewTranscript {
    enum Lane { case preview, accurate }

    private var pieces: [RecognizerResult] = []
    private var committedThrough: TimeInterval = 0

    mutating func receive(_ result: RecognizerResult, from lane: Lane) -> [RecognizerResult] {
        switch lane {
        case .preview:
            // Fast and accurate recognition can segment the same speech
            // differently. Match on audio time, never on matching words.
            guard let start = result.audioStartSeconds, start.isFinite,
                  start >= committedThrough - 0.001 else { return [] }
            pieces.removeAll { !$0.isFinal || ($0.audioStartSeconds ?? 0) >= start }
            if !result.text.isEmpty { pieces.append(result) }
            // Keep UI state bounded if the accurate analyzer falls behind.
            if pieces.count > 32 { pieces.removeFirst(pieces.count - 32) }
            return [pendingText(source: result.source)]
        case .accurate:
            if !result.isFinal {
                // Slow volatile revisions must not overwrite fresher words.
                return pieces.isEmpty ? [result] : []
            }
            if let start = result.audioStartSeconds, let duration = result.audioDurationSeconds,
               start.isFinite, duration.isFinite, duration > 0 {
                committedThrough = max(committedThrough, start + duration)
                pieces.removeAll { ($0.audioStartSeconds ?? 0) < committedThrough - 0.001 }
            } else {
                pieces.removeAll()
            }
            // The UI clears its partial on a final. Restore any newer speech.
            return pieces.isEmpty ? [result] : [result, pendingText(source: result.source)]
        }
    }

    mutating func endPreview(source: AudioSourceType) -> RecognizerResult? {
        guard !pieces.isEmpty else { return nil }
        pieces.removeAll()
        return pendingText(source: source)
    }

    private func pendingText(source: AudioSourceType) -> RecognizerResult {
        let text = pieces.map { $0.text.trimmingCharacters(in: .whitespacesAndNewlines) }
            .joined(separator: " ")
        return RecognizerResult(text: text, isFinal: false, source: source)
    }
}
