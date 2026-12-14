package app

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// clearPauseHintCmd clears the "press p to resume first" flash after 2s.
func clearPauseHintCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg {
		return ClearPauseHintMsg{}
	})
}

// statusTickCmd schedules the next per-second status-bar redraw. The
// tick is what drives the recovery and last-seg-ago UI updates
// when no upstream events arrive.
func statusTickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		return StatusTickMsg{}
	})
}

// clearTransientErrorCmd fires after a delay to clear transient errors.
func clearTransientErrorCmd() tea.Cmd {
	return tea.Tick(5*time.Second, func(time.Time) tea.Msg {
		return ClearTransientErrorMsg{}
	})
}
