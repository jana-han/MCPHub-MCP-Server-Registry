package store

import (
	"context"
	"database/sql"
	"time"
)

// Call outcomes.
const (
	CallOK            = "ok"
	CallToolError     = "tool_error"     // the tool ran and reported a failure
	CallUpstreamError = "upstream_error" // the server could not be reached or broke
	CallDenied        = "denied"
	CallRateLimited   = "rate_limited"
	CallNeedsApproval = "approval_required" // waiting for a person
	CallRejected      = "rejected"          // a person said no
)

// Call is one log entry. Arguments and results are deliberately not recorded:
// they routinely hold personal data and secrets.
type Call struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Agent     string    `json:"agent"`
	Server    string    `json:"server"`
	Tool      string    `json:"tool"`
	Status    string    `json:"status"`
	LatencyMS int64     `json:"latencyMs"`
	Error     string    `json:"error,omitempty"`
}

func (s *Store) LogCall(ctx context.Context, c Call) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO calls (at, agent, server, tool, status, latency_ms, error)
		VALUES (?,?,?,?,?,?,?)`, c.At.UnixMilli(), c.Agent, c.Server, c.Tool, c.Status, c.LatencyMS, c.Error)
	return err
}

// CallFilter selects log entries; empty fields match everything.
type CallFilter struct {
	Agent, Server, Status string
	Before                int64 // only entries with a smaller ID, for paging
	Limit                 int
}

// Calls returns matching entries, newest first.
func (s *Store) Calls(ctx context.Context, f CallFilter) ([]Call, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, agent, server, tool, status, latency_ms, error FROM calls
		WHERE (?1='' OR agent=?1) AND (?2='' OR server=?2) AND (?3='' OR status=?3) AND (?4=0 OR id<?4)
		ORDER BY id DESC LIMIT ?5`, f.Agent, f.Server, f.Status, f.Before, f.Limit)
	return collect(rows, err, func(r *sql.Rows) (Call, error) {
		var c Call
		var at int64
		err := r.Scan(&c.ID, &at, &c.Agent, &c.Server, &c.Tool, &c.Status, &c.LatencyMS, &c.Error)
		c.At = time.UnixMilli(at).UTC()
		return c, err
	})
}

func (s *Store) PruneCalls(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM calls WHERE at < ?`, before.UnixMilli())
	return err
}

type Stats struct {
	Servers         int `json:"servers"`
	HealthyServers  int `json:"healthyServers"`
	Tools           int `json:"tools"`
	ToolsNeedReview int `json:"toolsNeedReview"`
	Agents          int `json:"agents"`
	Calls24h        int `json:"calls24h"`
	Failed24h       int `json:"failed24h"`  // tool_error and upstream_error
	Blocked24h      int `json:"blocked24h"` // denied, rate_limited and rejected
	// CallsToApprove counts calls waiting for a person now.
	CallsToApprove  int `json:"callsToApprove"`
	P95LatencyMS24h int `json:"p95LatencyMs24h"`
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	since := time.Now().Add(-24 * time.Hour).UnixMilli()
	// These calls never reach a server, so they are left out of the latency.
	err := s.db.QueryRowContext(ctx, `
		WITH recent AS (SELECT status, latency_ms FROM calls WHERE at >= ?1),
		     ran AS (SELECT latency_ms, percent_rank() OVER (ORDER BY latency_ms) AS r
		             FROM recent WHERE status NOT IN ('denied','rate_limited','rejected','approval_required'))
		SELECT (SELECT count(*) FROM servers),
		       (SELECT count(*) FROM servers WHERE enabled AND health='healthy'),
		       (SELECT count(*) FROM tools),
		       (SELECT count(*) FROM tools WHERE approved_hash IS NOT hash),
		       (SELECT count(*) FROM agents),
		       (SELECT count(*) FROM recent),
		       (SELECT count(*) FROM recent WHERE status IN ('tool_error','upstream_error')),
		       (SELECT count(*) FROM recent WHERE status IN ('denied','rate_limited','rejected')),
		       (SELECT count(*) FROM approvals WHERE status='pending' AND expires_at > ?2),
		       coalesce((SELECT max(latency_ms) FROM ran WHERE r <= 0.95), 0)`, since, nowMS()).
		Scan(&st.Servers, &st.HealthyServers, &st.Tools, &st.ToolsNeedReview, &st.Agents,
			&st.Calls24h, &st.Failed24h, &st.Blocked24h, &st.CallsToApprove, &st.P95LatencyMS24h)
	return st, err
}
