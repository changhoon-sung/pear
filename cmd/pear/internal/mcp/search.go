package mcp

import (
	"context"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"pear/internal/db"
)

func registerSearch(s *server.MCPServer, store *db.Store) {
	tool := mcp.NewTool("search",
		mcp.WithDescription("Search transcript segments by keyword. Each match includes its session ID."),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("Search text (matched with SQL LIKE)"),
		),
		mcp.WithString("session_id",
			mcp.Description("Scope search to a specific session"),
		),
		mcp.WithNumber("limit",
			mcp.Description("Maximum results (default 20, max 100)"),
		),
	)

	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		query, err := req.RequireString("query")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		sessionID := req.GetString("session_id", "")
		limit := clampLimit(req.GetInt("limit", 0), 20, 100)

		segments, err := store.SearchSegments(query, sessionID, limit)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		return jsonResult(formatSearchResults(segments))
	})
}

type searchResponse struct {
	Segments []searchSegment `json:"segments"`
}

type searchSegment struct {
	ID         string   `json:"id"`
	SessionID  string   `json:"session_id"`
	Text       string   `json:"text"`
	Source     string   `json:"source"`
	StartedAt  string   `json:"started_at"`
	Confidence *float64 `json:"confidence,omitempty"`
}

func formatSearchResults(segments []db.Segment) searchResponse {
	resp := searchResponse{
		Segments: make([]searchSegment, 0, len(segments)),
	}

	for _, seg := range segments {
		resp.Segments = append(resp.Segments, searchSegment{
			ID:         seg.ID,
			SessionID:  seg.SessionID,
			Text:       seg.Text,
			Source:     seg.Source,
			StartedAt:  seg.StartedAt.Format(time.RFC3339),
			Confidence: seg.Confidence,
		})
	}

	return resp
}
