package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A grant is sealed to the URL it was issued for, so it is never sent elsewhere.
func oauthAAD(srv Server) string { return fmt.Sprintf("oauth:%d:%s", srv.ID, srv.URL) }

// OAuthGrant returns what ConnectOAuth or SaveOAuthGrant stored, or ErrNotFound
// if srv is from before the last sign-in or sign-out.
func (s *Store) OAuthGrant(ctx context.Context, srv Server) ([]byte, error) {
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT grant_data FROM oauth WHERE server_id=? AND connected_at=?`,
		srv.ID, srv.ConnectedAt).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	plain, err := s.sealer.open(oauthAAD(srv), sealed)
	return []byte(plain), err
}

// ConnectOAuth stores a new sign-in, replacing any other. It fails if the
// server was changed while the admin was signing in.
func (s *Store) ConnectOAuth(ctx context.Context, srv Server, grant []byte) error {
	// max: two sign-ins within a millisecond must still differ.
	err := mustAffect(s.db.ExecContext(ctx, `INSERT INTO oauth (server_id, grant_data, connected_at)
		SELECT id, ?, ? FROM servers WHERE id=? AND url=? AND auth_header=''
		ON CONFLICT DO UPDATE SET grant_data=excluded.grant_data, connected_at=max(excluded.connected_at, connected_at+1)`,
		s.sealer.seal(oauthAAD(srv), string(grant)), nowMS(), srv.ID, srv.URL))
	if errors.Is(err, ErrNotFound) {
		return errors.New("the server was changed during the sign-in: try again")
	}
	return err
}

// SaveOAuthGrant stores refreshed tokens for the sign-in srv was read with.
func (s *Store) SaveOAuthGrant(ctx context.Context, srv Server, grant []byte) error {
	return mustAffect(s.db.ExecContext(ctx, `UPDATE oauth SET grant_data=? WHERE server_id=? AND connected_at=?`,
		s.sealer.seal(oauthAAD(srv), string(grant)), srv.ID, srv.ConnectedAt))
}

func (s *Store) DisconnectOAuth(ctx context.Context, serverID int64) error {
	return mustAffect(s.db.ExecContext(ctx, `DELETE FROM oauth WHERE server_id=?`, serverID))
}
