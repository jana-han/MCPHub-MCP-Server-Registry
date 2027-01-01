package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type Agent struct {
	ID            int64     `json:"-"`
	Name          string    `json:"name"`
	RatePerMinute int       `json:"ratePerMinute"`
	CreatedAt     time.Time `json:"createdAt"`
	// Grants maps a server slug to the tools allowed there; ["*"] is all.
	Grants map[string][]string `json:"grants"`
}

const agentCols = `a.id, a.name, a.rate_per_minute, a.created_at,
	(SELECT json_group_array(json_array(s.slug, g.tool)) FROM grants g JOIN servers s ON s.id = g.server_id
	 WHERE g.agent_id = a.id)`

func scanAgent(row interface{ Scan(...any) error }) (Agent, error) {
	var (
		a       Agent
		created int64
		grants  string
	)
	err := row.Scan(&a.ID, &a.Name, &a.RatePerMinute, &created, &grants)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	a.CreatedAt = time.UnixMilli(created).UTC()
	var pairs [][2]string
	if err := json.Unmarshal([]byte(grants), &pairs); err != nil {
		return a, err
	}
	a.Grants = map[string][]string{}
	for _, p := range pairs {
		a.Grants[p[0]] = append(a.Grants[p[0]], p[1])
	}
	return a, nil
}

// CreateAgent returns the agent's API key, which cannot be read again.
func (s *Store) CreateAgent(ctx context.Context, name string, ratePerMinute int) (string, error) {
	key, hash := newToken("mcph_")
	return key, mustAffect(s.db.ExecContext(ctx,
		`INSERT INTO agents (name, key_hash, rate_per_minute, created_at) VALUES (?,?,?,?)`,
		name, hash, ratePerMinute, nowMS()))
}

// RotateKey replaces the agent's API key; the old one stops working at once.
func (s *Store) RotateKey(ctx context.Context, id int64) (string, error) {
	key, hash := newToken("mcph_")
	return key, mustAffect(s.db.ExecContext(ctx, `UPDATE agents SET key_hash=? WHERE id=?`, hash, id))
}

func (s *Store) DeleteAgent(ctx context.Context, id int64) error {
	return mustAffect(s.db.ExecContext(ctx, `DELETE FROM agents WHERE id=?`, id))
}

func (s *Store) Agent(ctx context.Context, name string) (Agent, error) {
	return scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents a WHERE a.name=?`, name))
}

func (s *Store) AgentByKey(ctx context.Context, key string) (Agent, error) {
	return scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents a WHERE a.key_hash=?`, hashKey(key)))
}

func (s *Store) Agents(ctx context.Context) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+agentCols+` FROM agents a ORDER BY a.name`)
	return collect(rows, err, func(r *sql.Rows) (Agent, error) { return scanAgent(r) })
}

// SetGrants replaces what the agent may call on one server. No tools means no
// access.
func (s *Store) SetGrants(ctx context.Context, agentID, serverID int64, tools []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM grants WHERE agent_id=? AND server_id=?`, agentID, serverID); err != nil {
			return err
		}
		for _, t := range tools {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO grants VALUES (?,?,?)`, agentID, serverID, t); err != nil {
				return err
			}
		}
		return nil
	})
}
