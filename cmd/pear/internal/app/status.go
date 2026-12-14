package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"pear/internal/ui"
)

// renderStatusBar produces the U9 health-surface status bar. State
// label is highest priority; meters are the first to drop on
// narrow terminals (per the Refinements overflow policy).
func (m Model) renderStatusBar() string {
	state, isRecording := m.statusLabel()

	// Last-segment annotation. Computed even when zero so we can decide
	// whether to drop it under width pressure.
	lastSeg, lastSegPriority := m.lastSegmentAnnotation(isRecording)

	// Level meters. Only meaningful while recording or recovering.
	var meters string
	if isRecording {
		meters = renderSmoothedMeter("MIC", m.micLevel, m.micMeter, time.Now())
		if m.systemAudio {
			meters += "  " + renderSmoothedMeter("SYS", m.sysLevel, m.sysMeter, time.Now())
		}
	}

	// Pause hint flash (Shift+N while paused). Sits at the bottom of
	// the status bar but rendered inline here for compactness; clears
	// after ~2s.
	var hint string
	if m.pauseHint {
		hint = ui.DimStyle.Render("press p to resume first")
	}

	// #62: subtle model-readiness hints (transcription "preparing", and
	// the soft diarization states). The serious transcription-unavailable
	// case is NOT here — it gets the prominent banner in View().
	modelHint := m.modelStatusHint()

	return composeStatusBar(state, lastSeg, lastSegPriority, meters, modelHint, hint, m.width)
}

// modelStatusHint builds the subtle status-bar annotation for the #62
// model-readiness states that don't warrant the prominent banner:
//
//   - transcription "preparing" → "⏳ Preparing transcription model…"
//   - diarization "preparing"   → "Preparing speaker labels…"
//   - diarization "unavailable" → "Speaker labels unavailable"
//
// Transcription "preparing" takes precedence over the (soft) diarization
// hints when both apply — the user cares more about the transcript itself
// coming online than about speaker labels. Returns "" when nothing soft
// is pending. Transcription "unavailable" deliberately returns ""
// (handled by the prominent banner, not this subtle line).
func (m Model) modelStatusHint() string {
	if m.transcriptionState == ModelStatePreparing {
		return ui.ModelPreparingStyle.Render("⏳ Preparing transcription model…")
	}
	switch m.diarizationState {
	case ModelStatePreparing:
		return ui.DimStyle.Render("Preparing speaker labels…")
	case ModelStateUnavailable:
		return ui.DimStyle.Render("Speaker labels unavailable")
	}
	return ""
}

// statusLabel returns the leading state token and whether the daemon is
// in a "recording-ish" state where level meters carry information.
func (m Model) statusLabel() (label string, recordingish bool) {
	// DISCONNECTED takes priority over any stale daemon-side state when
	// the TUI is in its reconnect backoff loop.
	if m.reconnecting || (!m.connected && m.connError != "") {
		return ui.DisconnectedStyle.Render("◌ DISCONNECTED — daemon socket lost, reconnecting"), false
	}
	if !m.connected {
		return ui.IdleDotStyle.Render("◌ Connecting…"), false
	}

	// Permission-revoked surface is a more-specific FAILED variant.
	if m.permissionRevoked {
		return ui.FailedStyle.Render("✗ " + MicOrScreenPermissionRevoked + " — grant in System Settings"), false
	}

	switch m.engineStatus {
	case StatusRecording:
		return ui.RecordingDotStyle.Render("● REC"), true

	case StatusPaused:
		return ui.PausedStyle.Render("⏸ PAUSED"), false

	case StatusRecovering:
		gap := time.Since(m.recoveringStartedAt)
		if m.recoveringStartedAt.IsZero() {
			gap = 0
		}
		secs := int(gap.Seconds())
		return ui.RecoveringStyle.Render(fmt.Sprintf("⚠ RECOVERING — gap %ds", secs)), true

	case StatusError:
		return ui.FailedStyle.Render("✗ FAILED — see error"), false

	case StatusStarting:
		return ui.IdleDotStyle.Render("◌ STARTING"), false

	case StatusStopping:
		return ui.IdleDotStyle.Render("◌ STOPPING"), false

	case StatusIdle:
		// Legacy `recording: bool` may still be the only signal we have
		// from a daemon that hasn't been re-built against U9's wire.
		if m.recording {
			return ui.RecordingDotStyle.Render("● REC"), true
		}
		// An idle daemon needs an explicit start. Keep this warning visible.
		return ui.RecoveringStyle.Render("⚠ NOT CAPTURING — daemon idle"), false

	case StatusUnknown:
		// Unknown is not idle: we have no evidence capture is off, so it
		// must not borrow the warning above.
		if m.recording {
			return ui.RecordingDotStyle.Render("● REC"), true
		}
		return ui.IdleDotStyle.Render("○ IDLE"), false
	}

	return ui.IdleDotStyle.Render("○ " + string(m.engineStatus)), false
}

// lastSegmentAnnotation returns the "last segment Ns ago" suffix and a
// priority-tier (low / high). Empty string means don't render. Per R12
// the annotation only shows when ≥5s and turns yellow at ≥60s while
// not paused. Hidden entirely while paused (no audio is being captured).
func (m Model) lastSegmentAnnotation(isRecording bool) (text string, highPriority bool) {
	if m.engineStatus == StatusPaused {
		return "", false
	}
	if m.lastSegmentAt.IsZero() {
		return "", false
	}
	delta := time.Since(m.lastSegmentAt)
	if delta < 5*time.Second {
		return "", false
	}
	secs := int(delta.Seconds())
	label := fmt.Sprintf("last segment %ds ago", secs)
	if isRecording && delta >= 60*time.Second {
		return ui.LastSegWarnStyle.Render(label), true
	}
	return ui.DimStyle.Render(label), false
}

// composeStatusBar applies the status-bar overflow policy: state label
// is sticky; drop low-priority last-seg → level meters in
// that order if the assembled width exceeds the terminal width.
//
// Width=0 (no WindowSizeMsg yet) means render everything — no truncation.
//
// Hint sits on the right edge of the bar when present. `modelHint` is the
// subtle #62 model-readiness annotation; it's the first thing dropped
// under width pressure (it's purely informational) but kept ahead of the
// transient pause hint.
func composeStatusBar(state, lastSeg string, lastSegHigh bool, meters, modelHint, hint string, width int) string {
	parts := []string{state}
	suffixes := []string{} // appended after state, joined with "  "

	if lastSeg != "" {
		suffixes = append(suffixes, lastSeg)
	}
	if meters != "" {
		suffixes = append(suffixes, meters)
	}
	if modelHint != "" {
		suffixes = append(suffixes, modelHint)
	}
	if hint != "" {
		suffixes = append(suffixes, hint)
	}

	if width <= 0 {
		return strings.Join(append(parts, suffixes...), "  ")
	}

	// Drop priority order, lowest first:
	//   1. low-priority last-seg (only when the annotation is informational, not warning)
	//   2. level meters
	//   3. last-seg (high priority — yellow warn)
	//   4. #62 model-readiness hint (subtle)
	// We keep popping until the line fits.
	composed := func() string {
		return strings.Join(append([]string{state}, suffixes...), "  ")
	}
	for lipgloss.Width(composed()) > width && len(suffixes) > 0 {
		// Find the lowest-priority remaining suffix and drop it.
		idx := lowestPriorityIdx(suffixes, lastSeg, lastSegHigh, meters, modelHint, hint)
		if idx < 0 {
			break
		}
		suffixes = append(suffixes[:idx], suffixes[idx+1:]...)
	}

	out := composed()
	if lipgloss.Width(out) > width {
		// Last resort — truncate the state itself.
		out = truncateToWidth(out, width)
	}
	return out
}

// lowestPriorityIdx finds the index of the suffix to drop first under
// width pressure. Drop order:
//  1. last-seg when low-priority (informational only)
//  2. level meters
//  3. last-seg when high-priority (yellow warn)
//  4. #62 model-readiness hint (subtle, informational)
//  5. hint (kept until last — it's transient information that informs
//     the user about a just-pressed key)
func lowestPriorityIdx(suffixes []string, lastSeg string, lastSegHigh bool, meters, modelHint, hint string) int {
	// Build an ordered list of the candidates we'd drop.
	for _, target := range []string{
		// 1. Low-priority last-seg.
		conditionalString(!lastSegHigh, lastSeg),
		// 2. Meters.
		meters,
		// 3. High-priority last-seg.
		conditionalString(lastSegHigh, lastSeg),
		// 4. Model-readiness hint.
		modelHint,
	} {
		if target == "" {
			continue
		}
		for i, s := range suffixes {
			if s == target {
				return i
			}
		}
	}
	// Hint is preserved as long as anything else is droppable — but if
	// only the hint remains beyond state, drop it last.
	for i, s := range suffixes {
		if s == hint && hint != "" {
			return i
		}
	}
	return -1
}

func conditionalString(cond bool, s string) string {
	if cond {
		return s
	}
	return ""
}
