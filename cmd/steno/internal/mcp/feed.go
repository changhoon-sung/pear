package mcp

import (
	"context"
	"time"

	"github.com/jwulff/steno/internal/db"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerFeed(s *server.MCPServer, store *db.Store) {
	tool := mcp.NewTool("follow_transcript",
		mcp.WithDescription("Follow finalized speech across sessions in commit order. Omit after_cursor once to attach now, or start at 0 for history. Save next_cursor per agent and pass it back even after empty responses, pauses or session changes. Drain has_more immediately. Entries include session_id and text. Already marked duplicates are skipped; subsequent labels or dedup changes never replay an entry."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithNumber("after_cursor", mcp.Min(0), mcp.Max(9007199254740991)),
		mcp.WithNumber("limit", mcp.Min(1), mcp.Max(500), mcp.Description("Page size, default 100")),
		mcp.WithNumber("wait_ms", mcp.Min(0), mcp.Max(30000), mcp.Description("Wait for new text for up to this many milliseconds, default 0")))
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		for k := range req.GetArguments() {
			if k != "after_cursor" && k != "limit" && k != "wait_ms" {
				return mcp.NewToolResultError("unknown argument " + k), nil
			}
		}
		after, err := deltaInt(req, "after_cursor", -1, 0, 9007199254740991)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		limit, err := deltaInt(req, "limit", 100, 1, 500)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		wait, err := deltaInt(req, "wait_ms", 0, 0, 30000)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		page, err := store.FollowTranscript(ctx, after, limit, time.Duration(wait)*time.Millisecond)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(page)
	})
}
