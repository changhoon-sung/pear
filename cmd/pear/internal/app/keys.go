package app

import (
	tea "github.com/charmbracelet/bubbletea"
)

// handleKey processes key presses.
//
// First-launch banner intercepts ALL keypresses — any key dismisses it
// and writes the marker file. The intercept is intentionally lossy:
// the dismissing keypress does NOT also fire its usual binding, so the
// user can't accidentally start a recording action while still reading
// the banner.
func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.showFirstLaunchBanner {
		// q / ctrl+c still quit so the banner can't trap the user.
		switch msg.String() {
		case KeyQuit, KeyQuitUpper, KeyCtrlC:
			return m.quit()
		}
		m.showFirstLaunchBanner = false
		writeFirstLaunchMarker()
		return m, nil
	}

	if m.showHelp {
		return m.helpKey(msg.String())
	}
	if m.archive.open {
		if msg.String() != KeyCtrlC {
			return m.archiveKey(msg)
		}
		if m.archive.job != nil && m.archive.job.cancel != nil {
			m.archive.job.cancel()
		}
	}
	if m.enginePicker.open && msg.String() != KeyQuit && msg.String() != KeyQuitUpper && msg.String() != KeyCtrlC {
		return m.handleEngineKey(msg)
	}

	if m.discard.target != "" && msg.String() != KeyCtrlC {
		return m.handleDiscardKey(msg.String())
	}

	// Error modal intercepts E / esc to close.
	if m.showErrorModal {
		switch msg.String() {
		case KeyErrorHistory, KeyEsc:
			m.showErrorModal = false
			return m, nil
		case KeyQuit, KeyQuitUpper, KeyCtrlC:
			return m.quit()
		}
		// Other keys are no-ops while the modal is open.
		return m, nil
	}

	switch msg.String() {
	case KeyQuit, KeyQuitUpper, KeyCtrlC:
		return m.quit()

	case KeyHelp:
		m.showHelp, m.helpScroll = true, 0
		return m, nil
	case "/":
		m.archive = archiveView{open: true, recordings: true}
		return m.loadArchive(0)
	case KeyEngine:
		if m.connected && m.client != nil && !m.modePending {
			m.enginePicker = enginePicker{open: true, draft: m.currentEngine()}
		}
		return m, nil
	case KeyAudio:
		if !m.connected || m.client == nil || m.modePending {
			return m, nil
		}
		if m.engineStatus == StatusPaused {
			return m, func() tea.Msg { return PauseHintMsg{} }
		}
		if !m.recording || m.engineStatus != StatusRecording {
			return m, nil
		}
		draft := m.currentEngine()
		draft.system = !draft.system
		m.enginePicker = enginePicker{open: true, fromAudioKey: true, draft: draft}
		return m.applyEngine()
	case KeyNewSession:
		// U9: Shift+N = atomic session demarcate, never start/stop.
		if !m.connected || m.client == nil {
			return m, nil
		}
		if m.engineStatus == StatusPaused {
			// Flash a hint instead of sending the command — the
			// daemon would reject it anyway with
			// "press p to resume first" (CommandDispatcher).
			return m, func() tea.Msg { return PauseHintMsg{} }
		}
		// While recovering the daemon queues the demarcate (U10), so
		// it's safe to fire-and-forget.
		return m, demarcateCmd(m.client)

	case KeyPause:
		// Only an explicit resume ends a pause initiated here.
		if !m.connected || m.client == nil {
			return m, nil
		}
		if m.engineStatus == StatusPaused {
			return m, resumeCmd(m.client)
		}
		return m, pauseIndefiniteCmd(m.client)

	case KeyErrorHistory:
		// U9: toggle error-history modal.
		m.showErrorModal = !m.showErrorModal
		return m, nil

	case KeyHealthPulse:
		if !m.connected || m.client == nil {
			return m, nil
		}
		if m.engineStatus == StatusPaused {
			return m, func() tea.Msg { return PauseHintMsg{} }
		}
		m.healthPulseRetryPending = false
		m.healthPulseRestartAttempts = 0
		m.setHealthPulseNotice("Running health pulse...")
		return m, healthPulseCmd(m.client, true)

	case KeyDiscard:
		if !m.canDiscard() {
			return m.quit()
		}
		m.discard.target = m.sessionID
		return m, nil

	case KeyToggleDuplicates:
		// Toggle visibility of dedup-marked entries. The render loop
		// `continue`s past marked entries when this is true. Operates
		// purely on render state — m.entries is not mutated.
		m.hideDuplicates = !m.hideDuplicates
		// Hiding rows shrinks the scrollable range; keep the offset in it.
		m.transcriptScroll = min(m.transcriptScroll, m.maxTranscriptScroll())
		return m, nil

	case "j":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyDown})

	case "k":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyUp})

	case "up":
		m.transcriptLive = false
		if m.transcriptScroll > 0 {
			m.transcriptScroll--
		}
		return m, nil

	case "down":
		maxScroll := m.maxTranscriptScroll()
		m.transcriptScroll++
		if m.transcriptScroll >= maxScroll {
			m.transcriptScroll = maxScroll
			m.transcriptLive = true
		}
		return m, nil

		// `i` / `I` (cycle input device) was removed in the cluster-4 review
		// pass — the keybind mutated `m.deviceIndex` / `m.deviceName` locally
		// but never sent a daemon command, so the displayed device drifted
		// from the active capture device. See `keymap.go` for rationale.
	}

	return m, nil
}
