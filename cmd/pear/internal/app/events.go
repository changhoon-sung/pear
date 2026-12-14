package app

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

// ErrorEntry captures one non-transient error for the U9 ring buffer.
// Errors are surfaced via the `E` keybind error-history modal.
type ErrorEntry struct {
	Timestamp time.Time
	Message   string
}

// errorRingCapacity bounds the in-memory ring buffer. Errors past this
// are dropped (no disk persistence — per "Refinements" plan section).
const errorRingCapacity = 10

// Match the tokens sent by the Swift daemon on the error channel.
const MicOrScreenPermissionRevoked = "MIC_OR_SCREEN_PERMISSION_REVOKED"

// A missing display parks system audio while microphone capture continues.
const SystemAudioParkedNoDisplay = "SYSTEM_AUDIO_PARKED_NO_DISPLAY"

// These strings are shared with the daemon model_status event.
const (
	// Components.
	ModelComponentTranscription = "transcription" // Layer A — the transcript
	ModelComponentDiarization   = "diarization"   // Layer B — speaker labels

	// States.
	ModelStatePreparing   = "preparing"
	ModelStateReady       = "ready"
	ModelStateUnavailable = "unavailable"
)

// appendErrorHistory inserts an entry in the ring buffer, dropping the
// oldest when at capacity. Empty messages are ignored.
func (m *Model) appendErrorHistory(message string) {
	if message == "" {
		return
	}
	entry := ErrorEntry{Timestamp: time.Now(), Message: message}
	if len(m.errorHistory) >= errorRingCapacity {
		// Drop oldest by shifting; ring buffer with bounded slice.
		copy(m.errorHistory, m.errorHistory[1:])
		m.errorHistory[len(m.errorHistory)-1] = entry
		return
	}
	m.errorHistory = append(m.errorHistory, entry)
}

// One subscription carries updates for both audio sources.
func (m *Model) handleEvent(ev daemon.Event) tea.Cmd {
	switch ev.Event {
	case "partial":
		if ev.Text == "" {
			delete(m.partials, ev.Source)
		} else {
			m.partials[ev.Source] = ev.Text
		}

	case "segment":
		m.insertSegment(ev)
		if m.transcriptLive {
			m.scrollToBottom()
		}
		m.lastSegmentAt = time.Now()

	case "level":
		now := time.Now()
		if ev.Mic != nil {
			m.micLevel = *ev.Mic
			m.micMeter.update(*ev.Mic, now)
		}
		if ev.Sys != nil {
			m.sysLevel = *ev.Sys
			m.sysMeter.update(*ev.Sys, now)
		}

	case "status":
		m.recordingStatusChanged(ev)

	case "pause_state":
		m.applyPause(ev.Paused)

	case "dedup":
		if ev.SequenceNumber == nil || ev.DuplicateOfSequence == nil {
			return nil
		}
		if !m.markEntryDuplicate(ev.SessionID, *ev.SequenceNumber, *ev.DuplicateOfSequence) {
			m.rememberPendingDedup(ev.SessionID, *ev.SequenceNumber, *ev.DuplicateOfSequence)
		}

	case "model_status":
		reason := ""
		if ev.State == ModelStateUnavailable {
			reason = ev.Reason
		}
		switch ev.Component {
		case ModelComponentTranscription:
			m.transcriptionState, m.transcriptionReason = ev.State, reason
		case ModelComponentDiarization:
			m.diarizationState, m.diarizationReason = ev.State, reason
		}

	case "health_pulse":
		if ev.HealthPulseOK != nil && *ev.HealthPulseOK {
			return m.applyHealthPulseResult(true, ev.Message)
		}

		msg := ev.Message
		if msg == "" {
			msg = "HEALTH_PULSE_FAILED"
		}
		return m.applyHealthPulseResult(false, msg)

	case "speaker_label":
		m.labelSpeaker(ev)

	case "error":
		return m.handleDaemonError(ev)
	}
	return nil
}

func (m *Model) recordingStatusChanged(ev daemon.Event) {
	if ev.Recording == nil {
		return
	}
	m.recording = *ev.Recording
	if m.recording {
		// A confirmed recording clears previous failure and permission notices.
		m.statusText = "Recording"
		m.engineStatus = StatusRecording
		m.errorMessage = ""
		m.errorTransient = false
		m.permissionRevoked = false
		return
	}
	m.resetLevelMeters()
	// A stopped input can also mean that a pause is in effect.
	if m.engineStatus != StatusPaused {
		m.statusText = "Idle"
		m.engineStatus = StatusIdle
	}
	m.partials = make(map[string]string)
}

func (m *Model) labelSpeaker(ev daemon.Event) {
	// #61: the diarization merge assigned (or revised) a speaker for a
	// segment we already have in the live view. Find it by sequenceNumber
	// + (when present) sessionId, update its SpeakerID, and fold the UUID
	// into the per-session order so the renderer can resolve "Speaker N".
	if ev.SequenceNumber == nil || ev.SpeakerID == "" {
		return
	}
	seq := *ev.SequenceNumber
	for i := range m.entries {
		if m.entries[i].IsBoundary {
			continue
		}
		if m.entries[i].SeqNum != seq {
			continue
		}
		if ev.SessionID != "" && m.sessionID != "" && ev.SessionID != m.sessionID {
			continue
		}
		m.entries[i].SpeakerID = ev.SpeakerID
		break
	}
	m.noteSpeaker(ev.SpeakerID)
}

func (m *Model) handleDaemonError(ev daemon.Event) tea.Cmd {
	// U5 recovering / healed / recoveryExhausted are currently
	// multiplexed onto the error wire channel. Sniff the message
	// prefix to route to the right TUI state.
	switch {
	case strings.HasPrefix(ev.Message, SystemAudioParkedNoDisplay+":"):
		// #42: sys-audio is parked waiting for a display. Mic
		// keeps recording — engine status stays `.recording` —
		// so the chip in the header is the only visible signal.
		// Transient: don't add to the error-history ring buffer.
		m.systemAudioParked = true
		return nil

	case strings.HasPrefix(ev.Message, "recovering:"):
		m.engineStatus = StatusRecovering
		m.recoveringStartedAt = time.Now()
		// #42: `recovering:display:available` is the daemon's
		// confirmation that a display reappeared and the sys
		// pipeline is being re-armed. Clear the parked chip so
		// the user sees the rebuild attempt instead.
		if strings.Contains(ev.Message, "display:available") {
			m.systemAudioParked = false
		}
		// Treat as non-persistent — we don't show this in the
		// error bar, the status bar carries it.
		return nil

	case strings.HasPrefix(ev.Message, "healed:"):
		// The pipeline restart succeeded. If we're still in
		// recovering, drop back to recording. The next `status`
		// event will reaffirm.
		//
		// Not from `error` (#112 review): `healed:` is per-source,
		// and a system-audio heal can land while the microphone is
		// still surrendered. Leaving `error` waits for the daemon's
		// own `status` event, which a successful wake rebuild emits
		// (#109) and which also clears the stale error text.
		if m.engineStatus == StatusRecovering {
			m.engineStatus = StatusRecording
		}
		return nil

	case strings.HasPrefix(ev.Message, "recovery_exhausted:"):
		m.engineStatus = StatusError
		m.errorMessage = ev.Message
		m.errorTransient = false
		m.appendErrorHistory(ev.Message)
		if strings.Contains(ev.Message, MicOrScreenPermissionRevoked) {
			m.permissionRevoked = true
		}
		// Surrender supersedes parking — clear the chip so the
		// user sees the more serious failed-state surface.
		m.systemAudioParked = false
		return nil
	}

	// Generic error. Persist transient errors with the auto-clear,
	// add non-transient errors to the ring buffer.
	m.errorMessage = ev.Message
	if ev.Transient != nil && *ev.Transient {
		m.errorTransient = true
		return clearTransientErrorCmd()
	}
	m.errorTransient = false
	m.appendErrorHistory(ev.Message)
	return nil
}
