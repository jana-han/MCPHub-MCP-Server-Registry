package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func approvalFixture(t *testing.T, s *Store) (Agent, Server, Tool) {
	t.Helper()
	srv := addServer(t, s, "crm", "", "")
	must(t, s.SyncTools(ctx, srv.ID, []Tool{tool("refund")}))
	must(t, s.SetGuarded(ctx, srv.ID, "refund", true))
	_, err := s.CreateAgent(ctx, "a", 5)
	must(t, err)
	a, err := s.Agent(ctx, "a")
	must(t, err)
	tools, err := s.Tools(ctx, "crm", "")
	must(t, err)
	return a, srv, tools[0]
}

func decide(t *testing.T, s *Store, id int64, ttl time.Duration) {
	t.Helper()
	label, err := s.Decide(ctx, id, true, "ada", ttl)
	must(t, err)
	if want := fmt.Sprintf("request %d: a calling crm__refund", id); label != want {
		t.Fatalf("label = %q, want %q", label, want)
	}
}

func TestApprovalsExpire(t *testing.T) {
	s := newStore(t)
	a, srv, refund := approvalFixture(t, s)
	args := []byte(`{"amount":20}`)
	claim := func(ttl time.Duration, want string) int64 {
		t.Helper()
		id, status, _, err := s.ClaimApproval(ctx, a.ID, srv.ID, refund, args, ttl)
		must(t, err)
		if status != want {
			t.Fatalf("status = %s, want %s", status, want)
		}
		return id
	}
	const blink = 20 * time.Millisecond

	// A request nobody answered cannot be approved late.
	id := claim(blink, ApprovalPending)
	time.Sleep(2 * blink)
	if _, err := s.Decide(ctx, id, true, "ada", time.Hour); !errors.Is(err, ErrDecided) {
		t.Fatalf("late approval = %v", err)
	}
	// An approval nobody used runs out.
	id = claim(time.Hour, ApprovalPending)
	decide(t, s, id, blink)
	time.Sleep(2 * blink)
	claim(time.Hour, ApprovalPending)

	must(t, s.PruneApprovals(ctx))
	var left int
	must(t, s.db.QueryRow(`SELECT count(*) FROM approvals`).Scan(&left))
	if left != 1 {
		t.Fatalf("%d rows after pruning, want the live one", left)
	}
}

func TestApprovalArgumentsAreSealed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s := open(t, path, keyA)
	a, srv, refund := approvalFixture(t, s)
	args := []byte(`{"to":"ada@example.com"}`)
	id, _, _, err := s.ClaimApproval(ctx, a.ID, srv.ID, refund, args, time.Hour)
	must(t, err)
	for _, suffix := range []string{"", "-wal"} {
		if raw, _ := os.ReadFile(path + suffix); bytes.Contains(raw, []byte("ada@example.com")) {
			t.Fatal("arguments are in the database in the clear")
		}
	}
	s.Close()

	// Under another key nobody can see what they would approve, so it never runs.
	s = open(t, path, keyB)
	list, err := s.Approvals(ctx)
	must(t, err)
	if len(list) != 1 || list[0].Arguments != "" {
		t.Fatalf("approvals = %+v", list)
	}
	decide(t, s, id, time.Hour)
	if _, status, _, err := s.ClaimApproval(ctx, a.ID, srv.ID, refund, args, time.Hour); err != nil || status != ApprovalPending {
		t.Fatalf("claim = %s, %v", status, err)
	}
}

func TestWithdrawnToolIsStillGuardedWhenItReturns(t *testing.T) {
	s := newStore(t)
	_, srv, refund := approvalFixture(t, s)
	must(t, s.SyncTools(ctx, srv.ID, nil))
	must(t, s.SyncTools(ctx, srv.ID, []Tool{refund}))
	tools, err := s.Tools(ctx, "crm", "")
	must(t, err)
	if len(tools) != 1 || !tools[0].RequiresApproval {
		t.Fatalf("tools = %+v", tools)
	}
}
