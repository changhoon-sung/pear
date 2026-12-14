package app

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"pear/internal/daemon"
	"pear/internal/db"
)

// EngineStatus mirrors the Swift `EngineStatus` enum at
// `daemon/Sources/PearDaemon/Engine/RecordingEngineDelegate.swift`.
// Used by the U9 health-surface status bar.
type EngineStatus string

const (
	// StatusUnknown is the zero value (TUI hasn't seen a status yet).
	StatusUnknown    EngineStatus = ""
	StatusIdle       EngineStatus = "idle"
	StatusStarting   EngineStatus = "starting"
	StatusRecording  EngineStatus = "recording"
	StatusStopping   EngineStatus = "stopping"
	StatusError      EngineStatus = "error"
	StatusRecovering EngineStatus = "recovering"
	StatusPaused     EngineStatus = "paused"
)

// Model owns the terminal state and routes messages to feature handlers.
type Model struct {
	// Connection state
	client    *daemon.Client // command connection
	evClient  *daemon.Client // event subscription connection
	connected bool
	connError string

	// The status event only includes a recording flag. The UI also tracks
	// recovery, pause and error states from dedicated events.
	recording    bool
	engineStatus EngineStatus
	deviceName   string
	systemAudio  bool
	devices      []string

	// Health checks run on demand or once after attach if enabled.
	healthPulseNotice          string
	healthPulseFailure         string
	healthPulseTriggered       bool
	healthPulseRetryPending    bool
	healthPulseRestartAttempts int

	recoveringStartedAt time.Time

	permissionRevoked bool

	// The microphone stays live while system audio waits for a display.
	systemAudioParked bool

	lastSegmentAt time.Time

	// Model readiness is independent for transcription and speaker labels.
	transcriptionState  string
	transcriptionReason string
	diarizationState    string
	diarizationReason   string

	liveTranscript

	// Audio levels
	micLevel float32
	sysLevel float32
	micMeter meterEnvelope
	sysMeter meterEnvelope

	// Recognition settings confirmed by the daemon.
	recognitionModel        string
	locale                  string
	lowLatencyTranscription bool
	lowLatencySupported     bool
	modePending             bool

	width  int
	height int

	// Errors
	errorMessage   string
	errorTransient bool

	// E opens the last ten non-transient errors.
	errorHistory   []ErrorEntry
	showErrorModal bool
	showHelp       bool
	helpScroll     int

	pauseHint bool

	// First-launch consent banner. True when the marker file is absent;
	// dismissed by any keypress (which also writes the marker).
	showFirstLaunchBanner bool

	statusText string

	store           *db.Store
	archive         archiveView
	configPicker    configPicker
	minimumDuration *float64 // nil when connected to an older daemon
	discard         discardState

	// Only a fresh TUI launch can resume a stored pause.
	attached bool

	// Reconnect
	reconnecting     bool
	reconnectAttempt int
}

func New() Model {
	return Model{
		statusText:            "Connecting to pear-daemon...",
		liveTranscript:        newLiveTranscript(),
		showFirstLaunchBanner: shouldShowFirstLaunchBanner(),
	}
}

// Init returns the initial command — connect to the daemon and start
// the per-second tick for status-bar elapsed time / last-seg-ago redraw.
func (m Model) Init() tea.Cmd {
	return tea.Batch(connectCmd(), statusTickCmd())
}

// Update processes messages and returns the updated model and any commands.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if reply, ok := msg.(connectionMsg); ok {
		if reply.source == nil || (reply.source != m.client && reply.source != m.evClient) {
			return m, nil
		}
		msg = reply.body
	}
	switch msg := msg.(type) {
	case archiveResult:
		return m.archiveResult(msg)

	case tea.KeyMsg:
		return m.handleKey(msg)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.archive.reader != nil {
			m.archive.reader.layout(m.width, m.height)
		}
		return m, nil

	case DaemonConnectedMsg:
		return m.connectedToDaemon(msg)
	case DaemonConnectErrorMsg:
		return m.connectionFailed(msg)
	case DaemonEventErrorMsg:
		return m.disconnected(msg)

	case DaemonEventMsg:
		if !m.connected || m.evClient == nil {
			return m, nil
		}
		cmd := m.handleEvent(msg.Event)
		// Continue reading events on event client
		return m, tea.Batch(cmd, readEventCmd(m.evClient))

	case ReconnectTickMsg:
		if m.connected || !m.reconnecting {
			return m, nil
		}
		m.reconnectAttempt++
		return m, connectCmd()

	case storeOpenedMsg:
		if m.store != nil && m.store != msg.store {
			m.store.Close()
		}
		m.store = msg.store
		if m.archive.open && m.archive.job == nil && !m.archive.editing && m.archive.confirm == "" {
			return m.loadArchive(0)
		}
		return m, nil

	case clearPulsePassedMsg:
		if m.healthPulseNotice == pulsePassed {
			m.healthPulseNotice = ""
		}
		return m, nil

	case ClearTransientErrorMsg:
		if m.errorTransient {
			m.errorMessage = ""
			m.errorTransient = false
		}
		return m, nil

	case discardResponseMsg:
		return m.finishDiscard(msg)
	case EngineResponseMsg:
		return m.engineChanged(msg)
	case StatusResponseMsg:
		return m.statusReceived(msg.Response)
	case DevicesResponseMsg:
		if msg.Response.Devices != nil {
			m.devices = msg.Response.Devices
		}
		return m, nil
	case HealthPulseResponseMsg:
		return m.healthPulseReceived(msg)
	case StartResponseMsg:
		return m.recordingStarted(msg.Response)
	case StopResponseMsg:
		return m.recordingStopped(msg.Response)
	case PauseResponseMsg:
		return m.pauseAcknowledged(msg.Response)
	case DemarcateResponseMsg:
		return m.boundaryAcknowledged(msg.Response)

	case PauseHintMsg:
		m.pauseHint = true
		return m, clearPauseHintCmd()

	case ClearPauseHintMsg:
		m.pauseHint = false
		return m, nil

	case StatusTickMsg:
		// Schedule the next tick. The render is implicit — the next
		// view call recomputes elapsed times against
		// the current wall clock.
		return m, statusTickCmd()
	}

	return m, nil
}
