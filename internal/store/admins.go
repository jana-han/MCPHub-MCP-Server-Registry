package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Role is what an admin may do. Each role includes the ones before it.
type Role string

const (
	RoleViewer   Role = "viewer"   // sees everything but call arguments and the admins
	RoleApprover Role = "approver" // also decides on calls that need approval
	RoleAdmin    Role = "admin"    // also changes anything
)

var rank = map[Role]int{RoleViewer: 1, RoleApprover: 2, RoleAdmin: 3}

func (r Role) Valid() bool              { return rank[r] > 0 }
func (r Role) Includes(other Role) bool { return rank[r] >= rank[other] }

type Admin struct {
	Name      string    `json:"name"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

func scanAdmin(row interface{ Scan(...any) error }) (Admin, error) {
	var a Admin
	var created int64
	err := row.Scan(&a.Name, &a.Role, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	a.CreatedAt = time.UnixMilli(created).UTC()
	return a, err
}

// CreateAdmin returns the admin's token, which cannot be read again.
func (s *Store) CreateAdmin(ctx context.Context, name string, role Role) (string, error) {
	token, hash := newToken("mcpha_")
	return token, mustAffect(s.db.ExecContext(ctx,
		`INSERT INTO admins (name, role, token_hash, created_at) VALUES (?,?,?,?)`, name, role, hash, nowMS()))
}

func (s *Store) DeleteAdmin(ctx context.Context, name string) error {
	return mustAffect(s.db.ExecContext(ctx, `DELETE FROM admins WHERE name=?`, name))
}

func (s *Store) AdminByToken(ctx context.Context, token string) (Admin, error) {
	return scanAdmin(s.db.QueryRowContext(ctx, `SELECT name, role, created_at FROM admins WHERE token_hash=?`, hashKey(token)))
}

func (s *Store) Admins(ctx context.Context) ([]Admin, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, role, created_at FROM admins ORDER BY name`)
	return collect(rows, err, func(r *sql.Rows) (Admin, error) { return scanAdmin(r) })
}

// Change is one thing an admin did.
type Change struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Admin  string    `json:"admin"`
	Action string    `json:"action"`
	Target string    `json:"target"`
}

func (s *Store) LogChange(ctx context.Context, admin, action, target string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit (at, admin, action, target) VALUES (?,?,?,?)`, nowMS(), admin, action, target)
	return err
}

// Changes returns what admins did, newest first. before is as in CallFilter.
func (s *Store) Changes(ctx context.Context, before int64, limit int) ([]Change, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, admin, action, target FROM audit
		WHERE (?1=0 OR id<?1) ORDER BY id DESC LIMIT ?2`, before, limit)
	return collect(rows, err, func(r *sql.Rows) (Change, error) {
		var c Change
		var at int64
		err := r.Scan(&c.ID, &at, &c.Admin, &c.Action, &c.Target)
		c.At = time.UnixMilli(at).UTC()
		return c, err
	})
}
