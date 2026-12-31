package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
)

// Tool review states.
const (
	ToolApproved = "approved"
	ToolNew      = "new"     // appeared after the server was registered
	ToolChanged  = "changed" // differs from the definition that was approved
)

type Tool struct {
	Server      string          `json:"server"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Definition  json.RawMessage `json:"definition"`
	Hash        string          `json:"hash"`
	State       string          `json:"state"`
	// RequiresApproval means a person must approve every call.
	RequiresApproval bool `json:"requiresApproval"`
}

const toolCols = `s.slug, t.name, t.description, t.definition, t.hash,
	CASE WHEN t.approved_hash IS NULL THEN 'new' WHEN t.approved_hash = t.hash THEN 'approved' ELSE 'changed' END,
	EXISTS (SELECT 1 FROM guarded_tools x WHERE x.server_id = t.server_id AND x.tool = t.name)`

func scanTool(r *sql.Rows) (Tool, error) {
	var t Tool
	var def string
	err := r.Scan(&t.Server, &t.Name, &t.Description, &def, &t.Hash, &t.State, &t.RequiresApproval)
	t.Definition = json.RawMessage(def)
	return t, err
}

// SyncTools replaces a server's tool list with what it currently advertises.
//
// The first list is trusted, because an admin has just registered the server.
// After that, a new or altered definition stays blocked until ApproveTool.
func (s *Store) SyncTools(ctx context.Context, serverID int64, tools []Tool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var synced bool
		if err := tx.QueryRowContext(ctx, `SELECT synced FROM servers WHERE id=?`, serverID).Scan(&synced); err != nil {
			return err
		}
		names := make([]string, 0, len(tools))
		for _, t := range tools {
			sum := sha256.Sum256(t.Definition)
			hash := hex.EncodeToString(sum[:])
			var approved any
			if !synced {
				approved = hash
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO tools
				(server_id, name, description, definition, hash, approved_hash) VALUES (?,?,?,?,?,?)
				ON CONFLICT DO UPDATE SET description=excluded.description,
					definition=excluded.definition, hash=excluded.hash`,
				serverID, t.Name, t.Description, string(t.Definition), hash, approved); err != nil {
				return err
			}
			names = append(names, t.Name)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tools WHERE server_id=?
			AND name NOT IN (SELECT value FROM json_each(?))`, serverID, toJSON(names)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE servers SET synced=1 WHERE id=?`, serverID)
		return err
	})
}

// Tools searches the catalogue. An empty slug means every server.
func (s *Store) Tools(ctx context.Context, slug, q string) ([]Tool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+toolCols+` FROM tools t JOIN servers s ON s.id = t.server_id
		WHERE (?1 = '' OR s.slug = ?1) AND t.name||' '||t.description LIKE ?2 ESCAPE '\'
		ORDER BY s.slug, t.name`, slug, likeArg(q))
	return collect(rows, err, scanTool)
}

// ApproveTool approves the definition with the given hash, which must still be
// the current one: the reviewer approves what they read, not what replaced it.
func (s *Store) ApproveTool(ctx context.Context, serverID int64, name, hash string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var current string
		err := tx.QueryRowContext(ctx, `SELECT hash FROM tools WHERE server_id=? AND name=?`, serverID, name).Scan(&current)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current != hash {
			return ErrStale
		}
		_, err = tx.ExecContext(ctx, `UPDATE tools SET approved_hash=hash WHERE server_id=? AND name=?`, serverID, name)
		return err
	})
}

// PermittedTools lists what an agent may call now: granted, approved, and on an
// enabled server.
func (s *Store) PermittedTools(ctx context.Context, agentID int64) ([]Tool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+toolCols+` FROM tools t JOIN servers s ON s.id = t.server_id
		WHERE s.enabled AND t.approved_hash = t.hash AND EXISTS (SELECT 1 FROM grants g
			WHERE g.agent_id = ? AND g.server_id = s.id AND g.tool IN ('*', t.name))
		ORDER BY s.slug, t.name`, agentID)
	return collect(rows, err, scanTool)
}
