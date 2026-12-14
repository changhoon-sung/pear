package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestFirstLaunchBannerRendersWhenSet(t *testing.T) {
	m := New()
	m.showFirstLaunchBanner = true
	m.width = 120
	m.height = 30

	view := m.View()
	if strings.Contains(view, "always-on") || strings.Contains(view, "Recording started") {
		t.Error("first-launch banner must not claim recording is active")
	}
	if !strings.Contains(view, "Audio and text stay on this Mac") || !strings.Contains(view, "without transcripts") {
		t.Errorf("first-launch banner not rendered; view=\n%s", view)
	}
	if !strings.Contains(view, "Press any key to dismiss") {
		t.Errorf("dismiss prompt missing from banner; view=\n%s", view)
	}
}

func TestFirstLaunchBannerDismissedOnAnyKey(t *testing.T) {
	// Use a temp HOME so the marker file doesn't pollute the user's
	// real Application Support directory.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("PEAR_SUPPRESS_FIRST_LAUNCH_BANNER", "0")

	m := New()
	if !m.showFirstLaunchBanner {
		t.Fatal("banner should be shown on a fresh HOME")
	}

	m.width, m.height = 80, 24
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	got := updated.(Model)

	if got.showFirstLaunchBanner {
		t.Error("banner should be dismissed after any key")
	}

	// Marker file should have been written.
	markerPath := firstLaunchMarkerPath()
	if _, err := os.Stat(markerPath); err != nil {
		t.Errorf("marker file not written at %q: %v", markerPath, err)
	}

	// Re-creating Model should not re-show the banner.
	m2 := New()
	if m2.showFirstLaunchBanner {
		t.Error("banner should not re-show after marker is written")
	}
}

// TestFirstLaunchBannerShowsWhenStatErrors exercises the fix for the
// Copilot first-launch finding: a stat() error that's NOT IsNotExist
// (e.g. permission denied) must default to SHOW the banner.
//
// We can't easily inject a stat error from a unit test, so we test the
// HOME-unresolvable path (which returns "" from firstLaunchMarkerPath)
// and assert the banner is shown.
func TestFirstLaunchBannerShowsWhenMarkerPathUnresolvable(t *testing.T) {
	// Make UserHomeDir fail by clobbering HOME env. On darwin, with
	// HOME unset and no /etc/passwd lookup, os.UserHomeDir returns
	// an error → firstLaunchMarkerPath returns "" → safe default
	// must show the banner.
	t.Setenv("HOME", "")
	t.Setenv("PEAR_SUPPRESS_FIRST_LAUNCH_BANNER", "0")

	if !shouldShowFirstLaunchBanner() {
		t.Error("banner should show when HOME is unresolvable (over-disclose default)")
	}
}

// TestFirstLaunchBannerHidesWhenMarkerPresent confirms the positive
// case: marker exists → no banner. Anchor test for the inverted
// failure semantics.
func TestFirstLaunchBannerHidesWhenMarkerPresent(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("PEAR_SUPPRESS_FIRST_LAUNCH_BANNER", "0")

	// Create the marker.
	path := firstLaunchMarkerPath()
	if path == "" {
		t.Fatal("expected non-empty marker path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	if shouldShowFirstLaunchBanner() {
		t.Error("banner should be hidden when marker exists")
	}
}

// TestFirstLaunchBannerShowsWhenMarkerAbsent confirms the IsNotExist
// path (the "first launch ever" baseline) still shows the banner.
func TestFirstLaunchBannerShowsWhenMarkerAbsent(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("PEAR_SUPPRESS_FIRST_LAUNCH_BANNER", "0")

	if !shouldShowFirstLaunchBanner() {
		t.Error("banner should show when marker is absent on a fresh HOME")
	}
}
