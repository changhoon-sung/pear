package app

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/jwulff/steno/internal/daemon"
)

type FastModeResponseMsg struct {
	Response daemon.Response
	Err      error
}

func fastModeCmd(client *daemon.Client, enabled, systemAudio bool) tea.Cmd {
	return engineCmd(client, daemon.Command{
		Cmd: "reconfigure", SystemAudio: daemon.BoolPtr(systemAudio), LowLatencyTranscription: daemon.BoolPtr(enabled),
	})
}

func engineCmd(client *daemon.Client, request daemon.Command) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		response, err := client.SendCommand(request)
		return FastModeResponseMsg{Response: response, Err: err}
	})
}
