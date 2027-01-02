package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	HealthUnknown   = "unknown"
	HealthHealthy   = "healthy"
	HealthUnhealthy = "unhealthy"
)

type Server struct {
	ID          int64    `json:"-"`
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	URL         string   `json:"url"`
	Tags        []string `json:"tags"`
	// AuthHeader names the credential header sent upstream; the value itself is
	// never serialised.
	AuthHeader string `json:"authHeader,omitempty"`
	Enabled    bool   `json:"enabled"`
	// OAuth means the hub is signed in to the server.
	OAuth bool `json:"oauth"`
	// ConnectedAt identifies that sign-in; 0 when there is none.
	ConnectedAt int64 `json:"-"`

	Health        string     `json:"health"`
	LastError     string     `json:"lastError,omitempty"`
	LastCheckedAt *time.Time `json:"lastCheckedAt,omitempty"`
	LatencyMS     int64      `json:"latencyMs"`
	// Availability is the fraction of health checks that passed, 0 to 1.
	Availability float64   `json:"availability"`
	ToolCount    int       `json:"toolCount"`
	ReviewCount  int       `json:"reviewCount"`
	CreatedAt    time.Time `json:"createdAt"`

	sealedAuth []byte
}

const serverCols = `s.id, s.slug, s.name, s.description, s.url, s.tags, s.auth_header, s.auth_value,
	s.enabled, s.health, s.last_error, s.last_checked_at, s.latency_ms,
	CASE s.checks_total WHEN 0 THEN 0.0 ELSE 1.0 * s.checks_ok / s.checks_total END,
	(SELECT count(*) FROM tools t WHERE t.server_id = s.id),
	(SELECT count(*) FROM tools t WHERE t.server_id = s.id AND t.approved_hash IS NOT t.hash),
	s.created_at, coalesce((SELECT o.connected_at FROM oauth o WHERE o.server_id = s.id), 0)`

func scanServer(row interface{ Scan(...any) error }) (Server, error) {
	var (
		s       Server
		tags    string
		checked sql.NullInt64
		created int64
	)
	err := row.Scan(&s.ID, &s.Slug, &s.Name, &s.Description, &s.URL, &tags, &s.AuthHeader, &s.sealedAuth,
		&s.Enabled, &s.Health, &s.LastError, &checked, &s.LatencyMS, &s.Availability,
		&s.ToolCount, &s.ReviewCount, &created, &s.ConnectedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	if err != nil {
		return s, err
	}
	if checked.Valid {
		t := time.UnixMilli(checked.Int64).UTC()
		s.LastCheckedAt = &t
	}
	s.CreatedAt = time.UnixMilli(created).UTC()
	s.OAuth = s.ConnectedAt != 0
	return s, json.Unmarshal([]byte(tags), &s.Tags)
}

// CreateServer inserts srv. authValue is the credential for srv.AuthHeader.
func (s *Store) CreateServer(ctx context.Context, srv Server, authValue string) error {
	var sealed []byte
	if srv.AuthHeader != "" {
		sealed = s.sealer.seal(srv.Slug, authValue)
	}
	return mustAffect(s.db.ExecContext(ctx, `INSERT INTO servers
		(slug, name, description, url, tags, auth_header, auth_value, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		srv.Slug, srv.Name, srv.Description, srv.URL, toJSON(srv.Tags), srv.AuthHeader, sealed, nowMS()))
}

// UpdateServer saves the editable fields of srv. A nil authValue keeps the
// stored credential. An OAuth sign-in ends if the URL changes or a credential
// takes its place.
func (s *Store) UpdateServer(ctx context.Context, srv Server, authValue *string) error {
	sealed := srv.sealedAuth
	if authValue != nil {
		sealed = nil
		if srv.AuthHeader != "" {
			sealed = s.sealer.seal(srv.Slug, *authValue)
		}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM oauth WHERE server_id=?1
			AND (?2<>'' OR ?3<>(SELECT url FROM servers WHERE id=?1))`, srv.ID, srv.AuthHeader, srv.URL); err != nil {
			return err
		}
		return mustAffect(tx.ExecContext(ctx, `UPDATE servers SET
			name=?, description=?, url=?, tags=?, auth_header=?, auth_value=?, enabled=? WHERE id=?`,
			srv.Name, srv.Description, srv.URL, toJSON(srv.Tags), srv.AuthHeader, sealed, srv.Enabled, srv.ID))
	})
}

func (s *Store) DeleteServer(ctx context.Context, id int64) error {
	return mustAffect(s.db.ExecContext(ctx, `DELETE FROM servers WHERE id=?`, id))
}

func (s *Store) Server(ctx context.Context, slug string) (Server, error) {
	return scanServer(s.db.QueryRowContext(ctx, `SELECT `+serverCols+` FROM servers s WHERE s.slug=?`, slug))
}

// Servers lists servers whose own text, tags or tools contain q.
func (s *Store) Servers(ctx context.Context, q string) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+serverCols+` FROM servers s
		WHERE s.slug||' '||s.name||' '||s.description||' '||s.tags LIKE ?1 ESCAPE '\'
		   OR EXISTS (SELECT 1 FROM tools t WHERE t.server_id = s.id
		              AND t.name||' '||t.description LIKE ?1 ESCAPE '\')
		ORDER BY s.slug`, likeArg(q))
	return collect(rows, err, func(r *sql.Rows) (Server, error) { return scanServer(r) })
}

// Credential returns the header to send upstream, or "" when there is none.
func (s *Store) Credential(srv Server) (header, value string, err error) {
	if srv.AuthHeader == "" {
		return "", "", nil
	}
	value, err = s.sealer.open(srv.Slug, srv.sealedAuth)
	return srv.AuthHeader, value, err
}

// RecordCheck stores the outcome of one health check.
func (s *Store) RecordCheck(ctx context.Context, serverID int64, latency time.Duration, checkErr error) error {
	health, msg, ok := HealthHealthy, "", 1
	if checkErr != nil {
		health, msg, ok = HealthUnhealthy, checkErr.Error(), 0
	}
	_, err := s.db.ExecContext(ctx, `UPDATE servers SET health=?, last_error=?, last_checked_at=?,
		latency_ms=?, checks_total=checks_total+1, checks_ok=checks_ok+? WHERE id=?`,
		health, msg, nowMS(), latency.Milliseconds(), ok, serverID)
	return err
}
