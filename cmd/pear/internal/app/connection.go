package app

import (
	"context"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
	"pear/internal/db"
)

// connectCmd ensures the daemon is running and connects with two connections:
// one for commands, one for event subscription.
func connectCmd() tea.Cmd {
	return func() tea.Msg {
		// Ensure daemon is running (auto-start if needed)
		mgr := daemon.NewManager()
		if err := mgr.EnsureRunning(context.Background()); err != nil {
			return DaemonConnectErrorMsg{Err: err}
		}

		return openDaemonClients()
	}
}

// Startup and a health-check restart must open the same two sockets.
func openDaemonClients() tea.Msg {
	sockPath := daemon.SocketPath()
	client, err := daemon.Connect(sockPath)
	if err != nil {
		return DaemonConnectErrorMsg{Err: err}
	}
	evClient, err := daemon.Connect(sockPath)
	if err != nil {
		client.Close()
		return DaemonConnectErrorMsg{Err: err}
	}
	return DaemonConnectedMsg{Client: client, EvClient: evClient}
}

// Bubble Tea commands can finish after a disconnect or a health-pulse
// restart. Keep their source so an old read never arms a second reader
// on the new connection or tears it down with a stale error.
type connectionMsg struct {
	source *daemon.Client
	body   tea.Msg
}

func onConnection(client *daemon.Client, cmd tea.Cmd) tea.Cmd {
	if client == nil {
		return nil
	}
	return func() tea.Msg {
		return connectionMsg{source: client, body: cmd()}
	}
}

func subscribeCmd(evClient *daemon.Client) tea.Cmd {
	return onConnection(evClient, func() tea.Msg {
		_, err := evClient.SendCommand(daemon.Command{Cmd: "subscribe"})
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return nextEvent(evClient)
	})
}

func nextEvent(client *daemon.Client) tea.Msg {
	ev, err := client.ReadEvent()
	if err != nil {
		return DaemonEventErrorMsg{Err: err}
	}
	return DaemonEventMsg{Event: ev}
}

func readEventCmd(evClient *daemon.Client) tea.Cmd {
	return onConnection(evClient, func() tea.Msg { return nextEvent(evClient) })
}

// attachStatusCmd runs the launch action only once. Socket reconnects and
// health-check restarts must not undo a pause made in this TUI.
func (m *Model) attachStatusCmd() tea.Cmd {
	client := m.client
	if m.attached {
		return statusCmd(client)
	}
	m.attached = true
	return onConnection(client, func() tea.Msg {
		r, err := client.SendCommand(daemon.Command{Cmd: "status"})
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		action, needed := launchAction(r)
		if !needed {
			return StatusResponseMsg{Response: r}
		}
		result, err := client.SendCommand(action)
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		if !result.OK {
			return StartResponseMsg{Response: result}
		}
		// Resume replies omit the restored device, locale and input mode.
		r, err = client.SendCommand(daemon.Command{Cmd: "status"})
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return StatusResponseMsg{Response: r}
	})
}

func launchAction(r daemon.Response) (daemon.Command, bool) {
	if !r.OK || (r.Recording != nil && *r.Recording) {
		return daemon.Command{}, false
	}
	if r.Status == string(StatusPaused) || (r.Paused != nil && *r.Paused) {
		return daemon.ResumeCmd(), true
	}
	if r.Status == string(StatusIdle) || (r.Status == string(StatusError) && r.SessionID == "") {
		return daemon.Command{Cmd: "start", Locale: r.Locale, Device: r.Device, SystemAudio: r.SystemAudio}, true
	}
	return daemon.Command{}, false
}

// statusCmd fetches daemon status.
func statusCmd(client *daemon.Client) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		resp, err := client.SendCommand(daemon.Command{Cmd: "status"})
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return StatusResponseMsg{Response: resp}
	})
}

// devicesCmd fetches available devices.
func devicesCmd(client *daemon.Client) tea.Cmd {
	return onConnection(client, func() tea.Msg {
		resp, err := client.SendCommand(daemon.Command{Cmd: "devices"})
		if err != nil {
			return DaemonEventErrorMsg{Err: err}
		}
		return DevicesResponseMsg{Response: resp}
	})
}

// reconnectCmd schedules a reconnection attempt with exponential backoff.
func reconnectCmd(attempt int) tea.Cmd {
	delay := time.Duration(1<<min(attempt, 4)) * time.Second // 1s, 2s, 4s, 8s, 16s cap
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return ReconnectTickMsg{}
	})
}

// openStoreCmd opens the SQLite store.
func openStoreCmd() tea.Cmd {
	return func() tea.Msg {
		dbPath := db.DefaultDBPath()
		if p := os.Getenv("PEAR_DB"); p != "" {
			dbPath = p
		}
		store, err := db.Open(dbPath)
		if err != nil {
			return nil // silently ignore if DB not available yet
		}
		return storeOpenedMsg{store: store}
	}
}

type storeOpenedMsg struct{ store *db.Store }

// Close both sockets together. Update rejects pending replies from either
// socket as soon as the client pointers have been cleared.
func (m *Model) closeClients() {
	if m.client != nil {
		m.client.Close()
	}
	if m.evClient != nil {
		m.evClient.Close()
	}
	m.client, m.evClient, m.connected = nil, nil, false
}

func (m Model) connectedToDaemon(msg DaemonConnectedMsg) (tea.Model, tea.Cmd) {
	m.client = msg.Client
	m.evClient = msg.EvClient
	m.connected = true
	m.connError = ""
	m.reconnecting = false
	m.reconnectAttempt = 0
	m.statusText = "Connected"
	// Subscribe on event client, fetch status/devices on command client.
	cmds := []tea.Cmd{
		subscribeCmd(m.evClient),
		m.attachStatusCmd(),
		devicesCmd(m.client),
		openStoreCmd(),
	}
	if m.healthPulseRetryPending {
		m.healthPulseRetryPending = false
		m.setHealthPulseNotice("Retrying health pulse...")
		cmds = append(cmds, healthPulseCmd(m.client, false))
	}
	return m, tea.Batch(cmds...)
}

func (m Model) connectionFailed(msg DaemonConnectErrorMsg) (tea.Model, tea.Cmd) {
	m.resetLevelMeters()
	m.connected = false
	m.connError = msg.Err.Error()
	// If the daemon binary isn't found, don't reconnect — it's a fatal config error
	if strings.Contains(m.connError, "not found") {
		m.reconnecting = false
		m.statusText = "Daemon not found"
		return m, nil
	}
	m.reconnecting = true
	m.statusText = "Daemon not running. Reconnecting..."
	return m, reconnectCmd(m.reconnectAttempt)
}

func (m Model) disconnected(msg DaemonEventErrorMsg) (tea.Model, tea.Cmd) {
	if !m.connected {
		return m, nil
	}
	m.enginePicker = enginePicker{}
	m.modePending = false
	m.discard = discardState{}
	m.healthPulseNotice = ""
	m.resetLevelMeters()

	m.connError = msg.Err.Error()
	m.statusText = "Disconnected. Reconnecting..."
	m.reconnecting = true

	m.closeClients()
	return m, reconnectCmd(m.reconnectAttempt)
}
