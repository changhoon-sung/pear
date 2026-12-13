package app

// Live shortcuts. Archive and transcript screens handle their own keys.
const (
	KeyHelp       = "?"
	KeyQuit       = "q"
	KeyQuitUpper  = "Q"
	KeyCtrlC      = "ctrl+c"
	KeyNewSession = "N"
	KeyTab        = "tab"
	KeyUp         = "up"
	KeyDown       = "down"
	KeyJ          = "j"
	KeyK          = "k"
	KeyEnter      = "enter"
	// U9 keybinds.
	KeyPause        = "p"
	KeyDiscard      = "d"
	KeyEngine       = "e"
	KeyAudio        = "a"
	KeyErrorHistory = "E"
	KeyEsc          = "esc"
	KeyHealthPulse  = "h"
	// Toggle visibility of dedup-marked entries between dimmed-visible
	// (default) and hidden. Per-TUI-session, not persisted.
	KeyToggleDuplicates = "D"
)
