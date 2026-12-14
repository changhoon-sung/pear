package db

import (
	"path/filepath"
	"testing"
)

func TestPearArchiveLocation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	want := filepath.Join(home, "Library", "Application Support", "Pear", "pear.sqlite")
	if got := DefaultDBPath(); got != want {
		t.Fatalf("archive path %q, want %q", got, want)
	}
}
