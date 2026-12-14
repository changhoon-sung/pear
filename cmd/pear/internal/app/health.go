package app

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
)

// healthPulseCmd asks the daemon to run the real speaker-to-mic health pulse.
func healthPulseCmd(client *daemon.Client, allowDaemonRestart bool) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		resp, err := client.SendCommand(daemon.HealthPulseCmd())
		if err != nil {
			return HealthPulseResponseMsg{
				Response: daemon.Response{
					OK:    false,
					Error: err.Error(),
				},
				AllowDaemonRestart: allowDaemonRestart,
			}
		}
		return HealthPulseResponseMsg{
			Response:           resp,
			AllowDaemonRestart: allowDaemonRestart,
		}
	})
}

func restartDaemonForHealthPulseCmd() tea.Cmd {
	return func() tea.Msg {
		mgr := daemon.NewManager()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		if err := mgr.Restart(ctx); err != nil {
			return DaemonConnectErrorMsg{Err: err}
		}

		return openDaemonClients()
	}
}

func (m Model) healthPulseReceived(msg HealthPulseResponseMsg) (tea.Model, tea.Cmd) {
	r := msg.Response
	if shouldRestartForHealthPulse(r, msg.AllowDaemonRestart, m.healthPulseRestartAttempts) {
		m.healthPulseRestartAttempts++
		m.healthPulseRetryPending = true
		m.configPicker = configPicker{}
		m.modePending = false
		m.discard = discardState{}

		m.statusText = "Restarting daemon for health pulse..."
		m.healthPulseNotice = ""
		m.healthPulseFailure = "Health pulse failed. Restarting daemon once..."
		m.errorMessage = m.healthPulseFailure
		m.errorTransient = true

		m.closeClients()
		return m, restartDaemonForHealthPulseCmd()
	}
	if r.HealthPulseOK != nil {
		message := r.Error
		if message == "" {
			message = "HEALTH_PULSE_FAILED"
		}
		return m, m.applyHealthPulseResult(*r.HealthPulseOK, message)
	}
	if !r.OK {
		msg := r.Error
		if msg == "" {
			msg = "HEALTH_PULSE_FAILED"
		}
		return m, m.applyHealthPulseResult(false, msg)
	}
	return m, nil
}

const pulsePassed = "Health pulse passed"

type clearPulsePassedMsg struct{}

func (m *Model) setHealthPulseNotice(notice string) {
	// Retrying a diagnostic may clear its own failure, never an independent capture error.
	if m.healthPulseFailure != "" && m.errorMessage == m.healthPulseFailure {
		m.errorMessage = ""
		m.errorTransient = false
	}
	m.healthPulseFailure = ""
	m.healthPulseNotice = notice
}

func (m *Model) applyHealthPulseResult(ok bool, message string) tea.Cmd {
	if ok {
		m.setHealthPulseNotice(pulsePassed)
		return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return clearPulsePassedMsg{} })
	}

	m.healthPulseNotice = ""
	if message == "" {
		message = "HEALTH_PULSE_FAILED"
	}
	m.engineStatus = StatusError
	if m.errorMessage != message || m.errorTransient {
		m.appendErrorHistory(message)
	}
	m.healthPulseFailure = message
	m.errorMessage = message
	m.errorTransient = false
	return nil
}

func shouldRestartForHealthPulse(resp daemon.Response, allowDaemonRestart bool, attempts int) bool {
	if !allowDaemonRestart || attempts >= 1 {
		return false
	}
	// cannotRun means the pulse never started (permissions not granted, TTS
	// unavailable). Restarting the daemon cannot fix that and would only
	// interrupt the recording.
	if resp.HealthPulseState == "cannotRun" {
		return false
	}
	if resp.HealthPulseOK != nil {
		return !*resp.HealthPulseOK
	}
	return !resp.OK
}
