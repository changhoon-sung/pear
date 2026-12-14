package app

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

// startCmd sends a start recording command.
func startCmd(client *daemon.Client, device string, sysAudio bool) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		cmd := daemon.Command{
			Cmd:         "start",
			Device:      device,
			SystemAudio: daemon.BoolPtr(sysAudio),
		}
		resp, err := client.SendCommand(cmd)
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return StartResponseMsg{Response: resp}
	})
}

// stopCmd sends a stop recording command.
//
// Retained on the protocol surface (and in the TUI command sender) for
// scripting / diagnostic use; the U9 keybind no longer reaches it.
func stopCmd(client *daemon.Client) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		resp, err := client.SendCommand(daemon.Command{Cmd: "stop"})
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return StopResponseMsg{Response: resp}
	})
}

// pauseIndefiniteCmd sends a `pause` command with no auto-resume. (U9)
func pauseIndefiniteCmd(client *daemon.Client) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		resp, err := client.SendCommand(daemon.PauseIndefiniteCmd())
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return PauseResponseMsg{Response: resp}
	})
}

// resumeCmd sends a `resume` command. (U9)
func resumeCmd(client *daemon.Client) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		resp, err := client.SendCommand(daemon.ResumeCmd())
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return PauseResponseMsg{Response: resp}
	})
}

// demarcateCmd sends a `demarcate` command (atomic session boundary). (U9)
func demarcateCmd(client *daemon.Client) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		resp, err := client.SendCommand(daemon.DemarcateCmd())
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return DemarcateResponseMsg{Response: resp}
	})
}

// Configuration fields can be omitted by older daemons. A status response
// advertises capabilities, while start only updates the fields it confirms.
func (m *Model) applyRecordingConfig(r daemon.Response) {
	m.selectSession(r.SessionID)
	if r.Locale != "" {
		m.locale = r.Locale
	}
	if r.Device != "" {
		m.deviceName = r.Device
	}
	if r.SystemAudio != nil {
		m.systemAudio = *r.SystemAudio
	}
	if r.LowLatencyTranscription != nil {
		m.lowLatencySupported = true
		m.lowLatencyTranscription = *r.LowLatencyTranscription
	}
}

func (m *Model) selectSession(id string) {
	if id == "" || id == m.sessionID {
		return
	}
	m.sessionID = id
	m.resetSpeakerOrder()
}

func (m Model) engineChanged(msg EngineResponseMsg) (tea.Model, tea.Cmd) {
	m.modePending = false
	if msg.Err != nil {
		return m.disconnected(DaemonEventErrorMsg{Err: msg.Err})
	}
	if !msg.Response.OK || msg.Response.LowLatencyTranscription == nil {
		m.errorMessage = msg.Response.Error
		if m.errorMessage == "" {
			m.errorMessage = "Restart Pear to enable mode switching."
		}
		m.errorTransient = true
		return m, tea.Batch(clearTransientErrorCmd(), statusCmd(m.client))
	}
	m.errorMessage = ""
	// The daemon clears each replaced recognizer's partial in event order.
	// An input toggle leaves the microphone's live preview untouched.
	if msg.Response.SessionID != "" && msg.Response.SessionID != m.sessionID {
		m.partials = make(map[string]string)
		m.entries = append(m.entries, TranscriptEntry{IsBoundary: true, Timestamp: time.Now()})
	} else if msg.Response.SystemAudio != nil && !*msg.Response.SystemAudio {
		delete(m.partials, "systemAudio")
	}

	return m.statusReceived(msg.Response)
}

func (m Model) statusReceived(r daemon.Response) (tea.Model, tea.Cmd) {
	m.recognitionModel = r.RecognitionModel
	if r.LowLatencyTranscription == nil {
		m.lowLatencySupported = false
	}
	m.applyRecordingConfig(r)

	if r.Recording != nil {
		m.recording = *r.Recording
	}

	if r.Status != "" {
		m.statusText = r.Status
		m.engineStatus = EngineStatus(r.Status)
	}
	// U10: status response carries pause-state on every status fetch
	// so a freshly-connected TUI sees the truth immediately.
	m.applyPause(r.Paused)
	// Only pulse on attach when the daemon's automatic-pulse opt-in is
	// on. A pulse speaks out loud and, on failure, restarts the
	// recording daemon, so it must not fire on every TUI launch by
	// default. `h` still runs one on demand.
	automatic := r.HealthPulseAutomatic != nil && *r.HealthPulseAutomatic
	if automatic && !m.healthPulseTriggered && m.recording && m.sessionID != "" && m.client != nil {
		m.healthPulseTriggered = true
		m.healthPulseRetryPending = false
		m.healthPulseRestartAttempts = 0
		m.setHealthPulseNotice("Running health pulse...")
		return m, healthPulseCmd(m.client, true)
	}
	return m, nil
}

func (m Model) recordingStarted(r daemon.Response) (tea.Model, tea.Cmd) {
	if !r.OK {
		m.errorMessage = r.Error
		m.errorTransient = true
		return m, clearTransientErrorCmd()
	}
	if r.RecognitionModel != "" {
		m.recognitionModel = r.RecognitionModel
	}
	m.applyRecordingConfig(r)
	m.recording = true
	m.statusText = "Recording"
	return m, nil
}

func (m Model) recordingStopped(r daemon.Response) (tea.Model, tea.Cmd) {
	if r.OK {
		m.recording = false
		m.resetLevelMeters()
		m.partials = make(map[string]string)
		m.statusText = "Idle"
	} else {
		m.errorMessage = r.Error
	}
	return m, nil
}

func (m Model) pauseAcknowledged(r daemon.Response) (tea.Model, tea.Cmd) {
	if !r.OK {
		return m.sessionCommandFailed(r.Error)
	}
	// Discard must target the exact session the daemon paused.
	m.selectSession(r.SessionID)
	return m, nil
}

func (m Model) boundaryAcknowledged(r daemon.Response) (tea.Model, tea.Cmd) {
	if !r.OK {
		return m.sessionCommandFailed(r.Error)
	}
	// The boundary is local display feedback, including when a recovering
	// daemon queues the split and still reports the current session ID.
	m.entries = append(m.entries, TranscriptEntry{Timestamp: time.Now(), IsBoundary: true})
	if m.transcriptLive {
		m.scrollToBottom()
	}
	m.selectSession(r.SessionID)
	return m, nil
}

func (m Model) sessionCommandFailed(message string) (tea.Model, tea.Cmd) {
	m.appendErrorHistory(message)
	m.errorMessage = message
	m.errorTransient = true
	return m, clearTransientErrorCmd()
}

func (m *Model) applyPause(paused *bool) {
	if paused == nil {
		return
	}
	if *paused {
		m.resetLevelMeters()
		m.engineStatus = StatusPaused
		// Pausing tears down the sys pipeline, so any prior parked
		// state is no longer meaningful. Clear the chip annotation.
		m.systemAudioParked = false
		return
	}
	// A failed resume may already have reported a permission or engine error.
	if m.engineStatus == StatusPaused && !m.permissionRevoked {
		m.engineStatus = StatusRecording
	}
}
