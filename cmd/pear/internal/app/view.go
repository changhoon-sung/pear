package app

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"pear/internal/ui"
)

// View renders the full TUI.
func (m Model) View() string {
	if m.width == 0 {
		return "Initializing..."
	}

	if m.showHelp {
		return m.renderHelp()
	}
	if m.archive.open {
		return m.renderArchive()
	}
	if m.enginePicker.open {
		return m.renderEnginePicker()
	}
	if m.discard.target != "" {
		return m.renderDiscard()
	}
	top, bottom, height := m.liveFrame()
	panel := m.renderTranscriptPanel(m.transcriptPanelWidth(), height)
	return strings.Join([]string{top, panel, bottom}, "\n")
}

// Use the same panel height for scrolling and drawing. Both the shortcuts
// and the space occupied by notices can change while the terminal is open.
func (m Model) liveFrame() (top, bottom string, height int) {
	above := []string{truncateToWidth(m.renderHeader(), m.width), m.renderStatusBar()}
	if m.showFirstLaunchBanner {
		above = append(above, m.renderFirstLaunchBanner())
	}
	if m.transcriptionState == ModelStateUnavailable {
		above = append(above, m.renderTranscriptionUnavailableBanner())
	}

	var below []string
	if m.showErrorModal {
		below = append(below, m.renderErrorModal())
	} else {
		if m.healthPulseNotice != "" {
			below = append(below, ui.HeaderStyle.Render(m.healthPulseNotice))
		}
		if m.errorMessage != "" {
			below = append(below, m.renderErrorBar())
		}
	}
	below = append(below, m.renderFooter())
	top, bottom = strings.Join(above, "\n"), strings.Join(below, "\n")
	height = m.height - lipgloss.Height(top) - lipgloss.Height(bottom)
	// On short terminals give the transcript the two divider rows instead.
	if height >= 5 {
		divider := ui.DividerStyle.Render(strings.Repeat("─", m.width))
		top += "\n" + divider
		bottom = divider + "\n" + bottom
		height -= 2
	}
	if m.height == 0 {
		height = 20
	}
	return top, bottom, max(1, height)
}

// renderTranscriptionUnavailableBanner shows the #62 prominent, persistent
// banner when the on-device transcription model is unavailable on this Mac.
// Headline plus the daemon-supplied reason (e.g. the Neural-Engine
// requirement), wrapped to fit the terminal width.
func (m Model) renderTranscriptionUnavailableBanner() string {
	w := m.width - 4
	if w < 20 {
		w = 20
	}
	headline := "Transcription unavailable — this Mac can't transcribe."
	body := headline
	if m.transcriptionReason != "" {
		body += "\n" + m.transcriptionReason
	}
	wrapped := wrapText(body, w)
	return ui.ModelUnavailableBannerStyle.Render(strings.Join(wrapped, "\n"))
}

// renderErrorModal renders the U9 error-history overlay.
func (m Model) renderErrorModal() string {
	if len(m.errorHistory) == 0 {
		body := ui.DimStyle.Render("No recent errors. (Press E or Esc to close.)")
		return ui.ErrorModalStyle.Render(body)
	}
	var lines []string
	lines = append(lines, ui.ErrorStyle.Render(fmt.Sprintf("Error history (%d / %d)", len(m.errorHistory), errorRingCapacity)))
	for i := len(m.errorHistory) - 1; i >= 0; i-- {
		entry := m.errorHistory[i]
		ts := ui.TimestampStyle.Render(entry.Timestamp.Format("[15:04:05]"))
		lines = append(lines, ts+" "+ui.ErrorTextStyle.Render(entry.Message))
	}
	lines = append(lines, ui.DimStyle.Render("Press E or Esc to close."))
	return ui.ErrorModalStyle.Render(strings.Join(lines, "\n"))
}

func (m Model) renderHeader() string {
	title := ui.WordmarkStyle.Render("PEAR")
	if m.recognitionModel == "nova-3" {
		title += " [CLOUD · Deepgram Nova-3]"
	}

	var deviceInfo string
	if m.deviceName != "" {
		deviceInfo = ui.DimStyle.Render(" — " + m.deviceName)
	}

	var audioMode string
	if m.systemAudio {
		if m.systemAudioParked {
			// #42: SCStream has been parked because no display is
			// attached. Mic continues recording, but sys is paused
			// until a display reappears — annotate the chip so the
			// user can tell at a glance.
			audioMode = ui.PausedStyle.Render(" [MIC + SYS — waiting for display]")
		} else {
			audioMode = ui.DimStyle.Render(" [MIC + SYS]")
		}
	}

	language := languageLabel(m.locale)
	mode := ""
	if m.lowLatencySupported && m.recognitionModel != "nova-3" {
		mode = " [ACCURATE]"
		if m.lowLatencyTranscription {
			mode = " [FAST + ACCURATE]"
		}
		if m.modePending {
			mode = " [Switching mode…]"
		}
	}
	suffix := audioMode + ui.DimStyle.Render(" ["+language+"]"+mode)
	if m.width > 0 {
		deviceInfo = truncateToWidth(deviceInfo, m.width-lipgloss.Width(title+suffix))
	}
	return title + deviceInfo + suffix
}

func (m Model) renderErrorBar() string {
	return ui.ErrorStyle.Render("Error: ") + ui.ErrorTextStyle.Render(m.errorMessage)
}

// Helpers
