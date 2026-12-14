package app

import (
	"os"
	"path/filepath"
	"strings"

	"pear/internal/ui"
)

// firstLaunchMarkerFile is the on-disk marker that suppresses the
// first-launch banner after dismissal. Lives in the same
// Application Support directory as the daemon socket and DB.
const firstLaunchMarkerFile = ".independent_archive_seen"

// The first-launch banner can appear before the daemon reports its status.
const firstLaunchBanner = "Audio and text stay on this Mac by default. Sessions without transcripts are deleted with their audio. Cloud recognition is opt-in. Press p to pause or resume. Press any key to dismiss."

// Show the privacy notice unless dismissal can be confirmed.
// Tests suppress it to avoid touching the user's home directory.
func shouldShowFirstLaunchBanner() bool {
	if os.Getenv("PEAR_SUPPRESS_FIRST_LAUNCH_BANNER") == "1" {
		return false
	}
	path := firstLaunchMarkerPath()
	if path == "" {
		return true
	}
	_, err := os.Stat(path)
	return err != nil
}

// firstLaunchMarkerPath returns the marker file path, or "" if HOME is
// unresolvable.
func firstLaunchMarkerPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "Pear", firstLaunchMarkerFile)
}

// writeFirstLaunchMarker creates the marker file on banner dismissal.
// Errors are silently ignored — the banner re-appearing on next launch
// is a tolerable failure mode.
func writeFirstLaunchMarker() {
	path := firstLaunchMarkerPath()
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		return
	}
	_ = f.Close()
}

// renderFirstLaunchBanner shows storage, privacy and shortcut information.
func (m Model) renderFirstLaunchBanner() string {
	// Wrap the message to fit width. Use lipgloss border styling for
	// visual prominence.
	w := m.width - 4
	if w < 20 {
		w = 20
	}
	wrapped := wrapText(firstLaunchBanner, w)
	body := strings.Join(wrapped, "\n")
	return ui.FirstLaunchBannerStyle.Render(body)
}
