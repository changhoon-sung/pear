package app

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/jwulff/steno/internal/daemon"
	"github.com/jwulff/steno/internal/ui"
)

type discardState struct {
	target  string
	pending bool
}

type discardResponseMsg struct{ response daemon.Response }

func (m Model) canDiscard() bool {
	return m.connected && m.client != nil && m.sessionID != "" && !m.modePending &&
		(m.engineStatus == StatusPaused || (m.recording && m.engineStatus == StatusRecording))
}

func (m Model) handleDiscardKey(key string) (tea.Model, tea.Cmd) {
	if m.discard.pending {
		return m, nil
	}
	target := m.discard.target
	if (key != "y" && key != "Y") || !m.canDiscard() || m.sessionID != target {
		m.discard = discardState{}
		return m, nil
	}
	m.discard.pending = true
	client := m.client
	return m, onConnection(client, func() tea.Msg {
		r, err := client.SendCommand(daemon.Command{Cmd: "discard", SessionID: target})
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return discardResponseMsg{response: r}
	})
}

func (m Model) finishDiscard(msg discardResponseMsg) (tea.Model, tea.Cmd) {
	if !m.discard.pending {
		return m, nil
	}
	r := msg.response
	target := m.discard.target
	m.discard = discardState{}
	if !r.OK || r.SessionID != target || r.Recording == nil || *r.Recording {
		m.errorMessage = r.Error
		if m.errorMessage == "" {
			m.errorMessage = "Discard was not confirmed. Check Archive."
		}
		m.errorTransient = true
		return m, tea.Batch(statusCmd(m.client), clearTransientErrorCmd())
	}
	return m.quit()
}

func (m Model) quit() (tea.Model, tea.Cmd) {
	m.client.Close()
	m.evClient.Close()
	m.client, m.evClient, m.connected = nil, nil, false
	return m, tea.Quit
}

func (m Model) renderDiscard() string {
	if m.discard.pending {
		return ui.HeaderStyle.Render("Discarding session…")
	}
	question := "Permanently delete the transcript and audio for this live session and quit?"
	return strings.Join([]string{
		ui.TitleStyle.Render("Discard session " + shortID(m.discard.target)),
		m.renderStatusBar(), "", ansi.Wrap(question, max(1, m.width), ""), "",
		"Discard & quit? " + ui.FooterKeyStyle.Render("[y/N]"),
	}, "\n")
}
