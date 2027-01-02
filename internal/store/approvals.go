package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Approval states.
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved" // the agent may make this call once
	ApprovalRejected = "rejected"
	ApprovalUsed     = "used"
)

// maxPending bounds how much one agent can put in front of the approvers.
const maxPending = 20

var (
	ErrDecided        = errors.New("this call was already decided, or has expired")
	ErrTooManyPending = errors.New("too many calls are waiting for approval")
)

// Approval is one call to a guarded tool.
type Approval struct {
	ID     int64  `json:"id"`
	Agent  string `json:"agent"`
	Server string `json:"server"`
	Tool   string `json:"tool"`
	// Arguments is the JSON text that will be sent. It is a string so that no
	// client rounds a number between the approver's eyes and the server.
	// Empty when it cannot be decrypted; such a call can never run.
	Arguments string    `json:"arguments"`
	Status    string    `json:"status"`
	DecidedBy string    `json:"decidedBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// approvalAAD ties sealed arguments to the call they belong to. Slugs hold no
// colon, so it never equals the one used for a server's credential.
func approvalAAD(agentID, serverID int64, tool, hash string) string {
	return fmt.Sprintf("approval:%d:%d:%s:%s", agentID, serverID, hash, tool)
}

// SetGuarded says whether every call to a tool needs a person's approval.
func (s *Store) SetGuarded(ctx context.Context, serverID int64, tool string, guarded bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tools WHERE server_id=? AND name=?)`,
			serverID, tool).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if guarded {
			_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO guarded_tools VALUES (?,?)`, serverID, tool)
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM guarded_tools WHERE server_id=? AND tool=?`, serverID, tool); err != nil {
			return err
		}
		// Nothing is left to decide, and an old approval must not outlive this.
		_, err := tx.ExecContext(ctx, `DELETE FROM approvals WHERE server_id=? AND tool=?`, serverID, tool)
		return err
	})
}

// ClaimApproval looks for a decision on exactly this call and returns its ID and
// state. ApprovalApproved means the approval has now been used up and the call
// may run once. A call not seen before is queued as pending for ttl, and isNew
// is true.
func (s *Store) ClaimApproval(ctx context.Context, agentID, serverID int64, t Tool, args []byte, ttl time.Duration) (id int64, status string, isNew bool, err error) {
	aad := approvalAAD(agentID, serverID, t.Name, t.Hash)
	err = s.tx(ctx, func(tx *sql.Tx) error {
		now := time.Now()
		type candidate struct {
			id     int64
			status string
			sealed []byte
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, status, arguments FROM approvals
			WHERE agent_id=? AND server_id=? AND tool=? AND tool_hash=? AND status<>'used' AND expires_at>?
			ORDER BY status='approved' DESC, id`, agentID, serverID, t.Name, t.Hash, now.UnixMilli())
		found, err := collect(rows, err, func(r *sql.Rows) (c candidate, err error) {
			return c, r.Scan(&c.id, &c.status, &c.sealed)
		})
		if err != nil {
			return err
		}
		for _, c := range found {
			if plain, err := s.sealer.open(aad, c.sealed); err != nil || !bytes.Equal([]byte(plain), args) {
				continue
			}
			id, status = c.id, c.status
			if status == ApprovalApproved {
				_, err = tx.ExecContext(ctx, `UPDATE approvals SET status='used' WHERE id=?`, id)
			}
			return err
		}
		var pending int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM approvals WHERE agent_id=? AND status='pending' AND expires_at>?`,
			agentID, now.UnixMilli()).Scan(&pending); err != nil {
			return err
		}
		if pending >= maxPending {
			return ErrTooManyPending
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO approvals
			(agent_id, server_id, tool, tool_hash, arguments, status, created_at, expires_at) VALUES (?,?,?,?,?,'pending',?,?)`,
			agentID, serverID, t.Name, t.Hash, s.sealer.seal(aad, string(args)), now.UnixMilli(), now.Add(ttl).UnixMilli())
		if err != nil {
			return err
		}
		status, isNew = ApprovalPending, true
		id, err = res.LastInsertId()
		return err
	})
	return id, status, isNew && err == nil, err
}

// ReturnApproval gives back an approval whose call certainly did not run.
func (s *Store) ReturnApproval(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE approvals SET status='approved' WHERE id=? AND status='used'`, id)
	return err
}

// Decide approves or rejects a call; the agent then has ttl to act on it. An
// approval can still be rejected until it is used. label describes the call, for
// the change log: the request itself is deleted once it expires.
func (s *Store) Decide(ctx context.Context, id int64, approve bool, by string, ttl time.Duration) (label string, err error) {
	status, from := ApprovalRejected, `('pending','approved')`
	if approve {
		status, from = ApprovalApproved, `('pending')`
	}
	now := time.Now()
	err = s.db.QueryRowContext(ctx, `UPDATE approvals SET status=?, decided_by=?, expires_at=?
		WHERE id=? AND expires_at>? AND status IN `+from+`
		RETURNING 'request '||id||': '||(SELECT name FROM agents WHERE id=agent_id)||' calling '||
			(SELECT slug FROM servers WHERE id=server_id)||'__'||tool`,
		status, by, now.Add(ttl).UnixMilli(), id, now.UnixMilli()).Scan(&label)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDecided
	}
	return label, err
}

// Approvals lists calls that have not expired: those waiting, oldest first, then
// the decided ones, newest first.
func (s *Store) Approvals(ctx context.Context) ([]Approval, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, a.name, s.slug, p.tool, p.status, p.decided_by, p.created_at, p.expires_at,
			p.agent_id, p.server_id, p.tool_hash, p.arguments
		FROM approvals p JOIN agents a ON a.id = p.agent_id JOIN servers s ON s.id = p.server_id
		WHERE p.expires_at > ?
		ORDER BY p.status<>'pending', CASE p.status WHEN 'pending' THEN p.id ELSE -p.id END`, nowMS())
	return collect(rows, err, func(r *sql.Rows) (Approval, error) {
		var (
			p                 Approval
			created, expires  int64
			agentID, serverID int64
			hash              string
			sealed            []byte
		)
		if err := r.Scan(&p.ID, &p.Agent, &p.Server, &p.Tool, &p.Status, &p.DecidedBy, &created, &expires,
			&agentID, &serverID, &hash, &sealed); err != nil {
			return p, err
		}
		p.CreatedAt, p.ExpiresAt = time.UnixMilli(created).UTC(), time.UnixMilli(expires).UTC()
		if plain, err := s.sealer.open(approvalAAD(agentID, serverID, p.Tool, hash), sealed); err == nil {
			var out bytes.Buffer
			if err := json.Indent(&out, []byte(plain), "", "  "); err != nil {
				return p, err
			}
			p.Arguments = out.String()
		}
		return p, nil
	})
}

func (s *Store) PruneApprovals(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM approvals WHERE expires_at <= ?`, nowMS())
	return err
}
