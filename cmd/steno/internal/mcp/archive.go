package mcp

import (
	"context"
	"time"

	"github.com/jwulff/steno/internal/db"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerArchive(s *server.MCPServer, store *db.Store) {
	tool := mcp.NewTool("search_archive",
		mcp.WithDescription("Find original passages and saved re-transcriptions by capture time, session, speaker, source and literal text, newest first. Use the returned id in the local player. Never returns audio."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("query"), mcp.WithString("session_id"), mcp.WithString("speaker_id"),
		mcp.WithString("source", mcp.Enum("microphone", "systemAudio")),
		mcp.WithString("from", mcp.Description("Inclusive RFC3339 timestamp")),
		mcp.WithString("until", mcp.Description("Exclusive RFC3339 timestamp")),
		mcp.WithNumber("limit", mcp.Min(1), mcp.Max(500)), mcp.WithNumber("offset", mcp.Min(0)))
	s.AddTool(tool, func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		f := db.ArchiveFilter{Query: req.GetString("query", ""), Session: req.GetString("session_id", ""),
			Speaker: req.GetString("speaker_id", ""), Source: req.GetString("source", "")}
		for k, target := range map[string]*time.Time{"from": &f.From, "until": &f.Until} {
			ts, err := parseOptionalTime(req.GetString(k, ""))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if ts != nil {
				*target = *ts
			}
		}
		limit, err := deltaInt(req, "limit", 30, 1, 500)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		offset, err := deltaInt(req, "offset", 0, 0, 9007199254740991)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		hits, err := store.Archive(f, limit, offset)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(hits)
	})
}
