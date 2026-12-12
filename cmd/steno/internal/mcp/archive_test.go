package mcp

import (
	"encoding/json"
	"testing"

	"github.com/jwulff/steno/internal/db"
)

func TestArchiveToolUsesCaptureWindow(t *testing.T) {
	s := testServer(t)
	raw := callTool(t, s, "search_archive", map[string]any{"session_id": "sess-2", "source": "systemAudio", "from": "2024-03-09T18:00:15Z", "until": "2024-03-09T18:00:25Z"})
	var rows []db.Passage
	if err := json.Unmarshal([]byte(raw), &rows); err != nil || len(rows) != 1 || rows[0].ID != "seg-2-2" {
		t.Fatalf("bad archive response: %s", raw)
	}
}
