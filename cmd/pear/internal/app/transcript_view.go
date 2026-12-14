package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"pear/internal/ui"
)

func (m *Model) scrollToBottom() {
	m.transcriptScroll = m.maxTranscriptScroll()
}

func (m Model) maxTranscriptScroll() int {
	totalLines := len(m.partials)
	for _, e := range m.entries {
		if m.hideDuplicates && e.Duplicate {
			continue
		}
		totalLines++
	}
	visible := max(1, m.transcriptVisibleLines()-1) // exclude the TRANSCRIPT header
	if totalLines <= visible {
		return 0
	}
	return totalLines - visible
}

func (m Model) transcriptVisibleLines() int {
	_, _, height := m.liveFrame()
	return height
}

func (m Model) transcriptPanelWidth() int {
	if m.width == 0 {
		return 60
	}
	return max(30, m.width)
}

func (m Model) renderTranscriptPanel(width, height int) string {
	// Header
	var badge string
	if m.transcriptLive {
		badge = ui.LiveBadgeStyle.Render(" LIVE")
	} else {
		badge = ui.ScrollBadgeStyle.Render(" SCROLL")
	}

	header := ui.PanelTitleActiveStyle.Render("TRANSCRIPT") + badge

	var lines []string
	lines = append(lines, header)

	contentHeight := height - 1 // subtract header line

	if !m.connected {
		if m.reconnecting {
			lines = append(lines, "")
			lines = append(lines, ui.ErrorTextStyle.Render("  Daemon disconnected. Reconnecting..."))
			if m.connError != "" {
				lines = append(lines, ui.DimStyle.Render("  "+m.connError))
			}
		} else if m.connError != "" {
			lines = append(lines, "")
			lines = append(lines, ui.ErrorStyle.Render("  "+m.connError))
			lines = append(lines, ui.DimStyle.Render("  Install with: make install"))
		} else {
			lines = append(lines, ui.DimStyle.Render("  Connecting to pear-daemon..."))
		}
	} else if len(m.entries) == 0 && len(m.partials) == 0 {
		if contentHeight > 2 {
			lines = append(lines, "")
		}
		if width >= 40 {
			lines = append(lines, ui.DimStyle.Render("  Listening… speak to see segments here."))
		} else {
			lines = append(lines, ui.DimStyle.Render("  Listening…"))
		}
		if width >= 44 {
			lines = append(lines, ui.DimStyle.Render("  Press p to pause or / to browse sessions."))
		}
	} else {
		// Build display lines from entries, wrapping long text
		// Prefix: "  [HH:MM:SS] [MIC] " = ~22 chars visible
		prefixWidth := 22
		textWidth := max(10, width-prefixWidth-2) // -2 for leading indent
		indentStr := strings.Repeat(" ", prefixWidth)

		var displayLines []string
		// Width budget for the boundary rule: the transcript panel is
		// `width` wide and the renderer indents each line by 2 spaces
		// in the wrapping pass below. Match that so the rule sits
		// flush with segment text.
		boundaryWidth := max(10, width-2)
		for _, e := range m.entriesForDisplay(contentHeight) {
			// Hide-mode (D keybind): skip marked entries entirely. The
			// dim+strike treatment is bypassed; m.entries is unchanged
			// so re-toggling restores visibility instantly.
			if m.hideDuplicates && e.Duplicate {
				continue
			}
			// Synthetic session-boundary marker (UI-only, inserted on a
			// successful DemarcateResponseMsg). Rendered as a horizontal
			// rule with a timestamp. No source, no sequence number.
			if e.IsBoundary {
				displayLines = append(displayLines,
					renderSessionBoundary(e.Timestamp, boundaryWidth))
				continue
			}
			// U9: heal-marker annotation — rendered on its own line
			// BEFORE the segment so the user sees "⚠ healed after Ns
			// gap" between two adjacent segments. Marker is keyed by
			// the seqNum of the FIRST post-recovery segment.
			if marker, ok := m.healMarkers[e.SeqNum]; ok && marker != "" {
				displayLines = append(displayLines, ui.HealMarkerStyle.Render("  ⚠ "+formatHealMarker(marker)))
			}
			var ts, src string
			// Prefix the segment text with "Speaker N: " when the daemon
			// has assigned this segment to a diarization cluster. The
			// label is per-session and 1-based by first-seen order; an
			// unassigned segment renders without a prefix so users of
			// pre-diarization sessions see no behaviour change.
			segText := e.Text
			if label := m.speakerLabel(e.SpeakerID); label != "" {
				segText = label + ": " + segText
			}
			if e.Duplicate {
				// Wrap the `↪ dup of #N` hint with the text so a full last
				// line cannot push it past the panel edge and get cut off.
				segText += fmt.Sprintf(" ↪ dup of #%d", e.DuplicateOfSeq)
			}
			wrapped := wrapText(segText, textWidth)
			srcLabel := "[MIC] "
			if e.Source == "systemAudio" {
				srcLabel = "[SYS] "
			}
			if e.Duplicate {
				// Marked as duplicate of a sys segment — render the row
				// dim + struck through. The `↪ dup of #N` hint was added
				// to segText above so it wraps with the text.
				ts = ui.DuplicateStyle.Render(e.Timestamp.Format("[15:04:05]"))
				src = ui.DuplicateStyle.Render(srcLabel)
				for i, wl := range wrapped {
					wrapped[i] = ui.DuplicateStyle.Render(wl)
				}
			} else {
				ts = ui.TimestampStyle.Render(e.Timestamp.Format("[15:04:05]"))
				if e.Source == "systemAudio" {
					src = ui.SysLabelStyle.Render(srcLabel)
				} else {
					src = ui.MicLabelStyle.Render(srcLabel)
				}
			}
			displayLines = append(displayLines, ts+" "+src+wrapped[0])
			for _, wl := range wrapped[1:] {
				displayLines = append(displayLines, indentStr+wl)
			}
		}

		// Partial text — render each source's partial as a separate line
		// Deterministic order: microphone first, then systemAudio
		for _, pSource := range []string{"microphone", "systemAudio"} {
			pText, ok := m.partials[pSource]
			if !ok {
				continue
			}
			ts := ui.TimestampStyle.Render(time.Now().Format("[15:04:05]"))
			src := ui.MicLabelStyle.Render("[MIC] ")
			if pSource == "systemAudio" {
				src = ui.SysLabelStyle.Render("[SYS] ")
			}
			wrapped := wrapText(pText+"▌", textWidth)
			partial := ui.PartialTextStyle.Render(wrapped[0])
			displayLines = append(displayLines, ts+" "+src+partial)
			for _, wl := range wrapped[1:] {
				displayLines = append(displayLines, indentStr+ui.PartialTextStyle.Render(wl))
			}
		}

		// Apply scroll
		start := 0
		if m.transcriptLive {
			if len(displayLines) > contentHeight {
				start = len(displayLines) - contentHeight
			}
		} else {
			// Clamp: hidden or late-marked duplicates can shrink the list
			// below a stored offset, which would otherwise render blank.
			start = min(m.transcriptScroll, max(0, len(displayLines)-contentHeight))
		}
		if start < 0 {
			start = 0
		}

		end := start + contentHeight
		if end > len(displayLines) {
			end = len(displayLines)
		}

		for i := start; i < end; i++ {
			lines = append(lines, "  "+displayLines[i])
		}
	}

	// Pad to height
	for len(lines) < height {
		lines = append(lines, "")
	}
	if len(lines) > height {
		lines = lines[:height]
	}

	return strings.Join(lines, "\n")
}

// renderSessionBoundary draws the UI-only session-boundary line shown
// in the transcript when a successful demarcate response arrives. The
// shape is `─── session boundary HH:MM:SS ───`, padded with em-dashes
// out to `width` cells. Matches the dim styling used for other
// non-segment annotations in the timeline (heal-marker, hint text).
func renderSessionBoundary(ts time.Time, width int) string {
	if width < 10 {
		width = 10
	}
	label := fmt.Sprintf(" session boundary %s ", ts.Format("15:04:05"))
	labelW := lipgloss.Width(label)
	if labelW >= width {
		// Pathologically narrow — return the label truncated, no rules.
		return ui.DimStyle.Render(truncateToWidth(label, width))
	}
	pad := width - labelW
	left := pad / 2
	right := pad - left
	rule := strings.Repeat("─", left) + label + strings.Repeat("─", right)
	return ui.DimStyle.Render(rule)
}

// formatHealMarker renders the heal marker
// (e.g. "after_gap:12s") as a friendly user-facing annotation.
func formatHealMarker(marker string) string {
	const prefix = "after_gap:"
	if strings.HasPrefix(marker, prefix) {
		return "healed after " + strings.TrimPrefix(marker, prefix) + " gap"
	}
	return "healed: " + marker
}
