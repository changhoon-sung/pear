package app

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/jwulff/steno/internal/daemon"
)

type EngineResponseMsg struct {
	Response daemon.Response
	Err      error
}

func engineCmd(client *daemon.Client, request daemon.Command) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		response, err := client.SendCommand(request)
		return EngineResponseMsg{Response: response, Err: err}
	})
}
