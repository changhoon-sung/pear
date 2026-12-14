package mcp

import (
	"context"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"pear/internal/db"
)

func registerSessions(s *server.MCPServer, store *db.Store) {
	// list_sessions
	listTool := mcp.NewTool("list_sessions",
		mcp.WithDescription("List recording sessions with optional filters. Returns sessions ordered by start time (newest first) with titles, place names when available, and segment counts."),
		mcp.WithNumber("limit",
			mcp.Description("Maximum number of sessions to return (default 20, max 100)"),
		),
		mcp.WithString("status",
			mcp.Description("Filter by status"),
			mcp.Enum("active", "completed", "interrupted"),
		),
		mcp.WithString("after",
			mcp.Description("Only sessions started after this time (ISO 8601 / RFC3339)"),
		),
		mcp.WithString("before",
			mcp.Description("Only sessions started before this time (ISO 8601 / RFC3339)"),
		),
	)

	s.AddTool(listTool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		limit := clampLimit(req.GetInt("limit", 0), 20, 100)
		status := req.GetString("status", "")

		after, err := parseOptionalTime(req.GetString("after", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		before, err := parseOptionalTime(req.GetString("before", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		sessions, err := store.ListSessions(limit, before, after, status)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		result := make([]sessionWithCountsBrief, 0, len(sessions))
		for _, swc := range sessions {
			result = append(result, sessionWithCountsBrief{
				sessionBrief: *formatSessionBrief(&swc.Session),
				SegmentCount: swc.Counts.Segments,
			})
		}

		return jsonResult(result)
	})

	// get_session
	getTool := mcp.NewTool("get_session",
		mcp.WithDescription("Get detailed info about a single recording session, including its title, location, segment count, and pipeline lag. Check `lag` before concluding a live session has gone quiet: a nonzero `recent_ingest_lag_seconds` means transcription is behind and more segments are still coming for audio that already happened."),
		mcp.WithString("session_id",
			mcp.Required(),
			mcp.Description("The session ID to look up"),
		),
	)

	s.AddTool(getTool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		sessionID, err := req.RequireString("session_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		sess, err := store.GetSession(sessionID)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if sess == nil {
			return mcp.NewToolResultError("session not found: " + sessionID), nil
		}

		counts, err := store.SessionCounts(sessionID)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		lag, err := store.SessionLag(sessionID, db.DefaultLagWindow, time.Now())
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		return jsonResult(formatSessionDetail(sess, counts, lag))
	})
}

// lagBrief is the JSON shape of db.SessionLag (#82). Present on a session
// with segments, absent otherwise — a zero-valued lag would read as
// healthy when the truth is "nothing recorded".
type lagBrief struct {
	AudioTimeAtMaxSequence     string  `json:"audio_time_at_max_sequence"`
	MaxAudioTime               string  `json:"max_audio_time"`
	SequenceFrontierLagSeconds float64 `json:"sequence_frontier_lag_seconds"`
	RecentIngestLagSeconds     float64 `json:"recent_ingest_lag_seconds"`
	RecentSampleCount          int     `json:"recent_sample_count"`
}

func formatLag(l *db.SessionLag) *lagBrief {
	if l == nil {
		return nil
	}
	return &lagBrief{
		AudioTimeAtMaxSequence:     l.AudioTimeAtMaxSequence.Format(time.RFC3339),
		MaxAudioTime:               l.MaxAudioTime.Format(time.RFC3339),
		SequenceFrontierLagSeconds: l.FrontierDivergence.Seconds(),
		RecentIngestLagSeconds:     l.RecentIngestLag.Seconds(),
		RecentSampleCount:          l.RecentSampleCount,
	}
}

type sessionDetailResponse struct {
	ID           string    `json:"id"`
	Title        string    `json:"title,omitempty"`
	LocationName string    `json:"location_name,omitempty"`
	Status       string    `json:"status"`
	Locale       string    `json:"locale"`
	StartedAt    string    `json:"started_at"`
	EndedAt      *string   `json:"ended_at,omitempty"`
	SegmentCount int       `json:"segment_count"`
	Lag          *lagBrief `json:"lag,omitempty"`
}

func formatSessionDetail(s *db.Session, counts db.SessionCounts, lag *db.SessionLag) sessionDetailResponse {
	resp := sessionDetailResponse{
		ID:           s.ID,
		Title:        s.Title,
		LocationName: s.LocationName,
		Status:       s.Status,
		Locale:       s.Locale,
		StartedAt:    s.StartedAt.Format(time.RFC3339),
		SegmentCount: counts.Segments,
		Lag:          formatLag(lag),
	}

	if s.EndedAt != nil {
		e := s.EndedAt.Format(time.RFC3339)
		resp.EndedAt = &e
	}

	return resp
}
