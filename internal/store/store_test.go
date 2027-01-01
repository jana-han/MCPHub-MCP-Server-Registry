package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	ctx  = context.Background()
	keyA = strings.Repeat("ab", 32)
	keyB = strings.Repeat("cd", 32)
)

func open(t *testing.T, path, key string) *Store {
	t.Helper()
	s, err := Open(path, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newStore(t *testing.T) *Store { return open(t, filepath.Join(t.TempDir(), "test.db"), keyA) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func addServer(t *testing.T, s *Store, slug, header, value string) Server {
	t.Helper()
	must(t, s.CreateServer(ctx, Server{Slug: slug, Name: slug, URL: "http://x", Tags: []string{}, AuthHeader: header}, value))
	srv, err := s.Server(ctx, slug)
	must(t, err)
	return srv
}

func tool(name string) Tool {
	return Tool{Name: name, Definition: json.RawMessage(`{"name":"` + name + `"}`)}
}

func TestSecretKeyMustBe32BytesOfHex(t *testing.T) {
	for _, key := range []string{"", "short", strings.Repeat("zz", 32), strings.Repeat("ab", 31)} {
		if _, err := Open(filepath.Join(t.TempDir(), "x.db"), key); err == nil {
			t.Errorf("accepted key %q", key)
		}
	}
}

func TestStateSurvivesReopening(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s := open(t, path, keyA)
	addServer(t, s, "crm", "X-Key", "secret")
	apiKey, err := s.CreateAgent(ctx, "a", 5)
	must(t, err)
	s.Close()

	s = open(t, path, keyA)
	if a, err := s.AgentByKey(ctx, apiKey); err != nil || a.Name != "a" || a.RatePerMinute != 5 {
		t.Fatalf("agent = %+v, %v", a, err)
	}
	srv, err := s.Server(ctx, "crm")
	must(t, err)
	if h, v, err := s.Credential(srv); err != nil || h != "X-Key" || v != "secret" {
		t.Fatalf("credential = %q %q %v", h, v, err)
	}
	s.Close()

	// With another key the credential is unreadable, not garbage.
	s = open(t, path, keyB)
	srv, err = s.Server(ctx, "crm")
	must(t, err)
	if _, v, err := s.Credential(srv); err == nil || v != "" {
		t.Fatalf("wrong key gave %q, %v", v, err)
	}
}

func TestCredentialIsBoundToItsServer(t *testing.T) {
	s := newStore(t)
	addServer(t, s, "a", "X-Key", "secret-a")
	addServer(t, s, "b", "X-Key", "secret-b")
	_, err := s.db.Exec(`UPDATE servers SET auth_value = (SELECT auth_value FROM servers WHERE slug='a') WHERE slug='b'`)
	must(t, err)
	b, err := s.Server(ctx, "b")
	must(t, err)
	if _, v, err := s.Credential(b); err == nil {
		t.Fatalf("b opened a's credential: %q", v)
	}
	_, err = s.db.Exec(`UPDATE servers SET auth_value = x'0102' WHERE slug='b'`)
	must(t, err)
	b, _ = s.Server(ctx, "b")
	if _, _, err := s.Credential(b); err == nil {
		t.Fatal("opened a truncated credential")
	}
}

func TestReplaceAndRemoveCredential(t *testing.T) {
	s := newStore(t)
	srv := addServer(t, s, "crm", "X-Key", "old")
	value := "new"
	must(t, s.UpdateServer(ctx, srv, &value))
	srv, _ = s.Server(ctx, "crm")
	if _, v, _ := s.Credential(srv); v != "new" {
		t.Fatalf("credential = %q", v)
	}
	srv.AuthHeader, value = "", ""
	must(t, s.UpdateServer(ctx, srv, &value))
	srv, _ = s.Server(ctx, "crm")
	if h, v, err := s.Credential(srv); h != "" || v != "" || err != nil || srv.sealedAuth != nil {
		t.Fatalf("credential = %q %q %v, still stored: %v", h, v, err, srv.sealedAuth != nil)
	}
}

func TestDeletingAServerRemovesItsToolsAndGrants(t *testing.T) {
	s := newStore(t)
	srv := addServer(t, s, "crm", "", "")
	must(t, s.SyncTools(ctx, srv.ID, []Tool{tool("read")}))
	_, err := s.CreateAgent(ctx, "a", 5)
	must(t, err)
	a, _ := s.Agent(ctx, "a")
	must(t, s.SetGrants(ctx, a.ID, srv.ID, []string{AllTools}))
	must(t, s.DeleteServer(ctx, srv.ID))
	if err := s.DeleteServer(ctx, srv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	// A new server with the same slug must not inherit the old grant.
	srv = addServer(t, s, "crm", "", "")
	must(t, s.SyncTools(ctx, srv.ID, []Tool{tool("read")}))
	if got, err := s.PermittedTools(ctx, a.ID); err != nil || len(got) != 0 {
		t.Fatalf("permitted = %+v, %v", got, err)
	}
}

func TestToolReview(t *testing.T) {
	s := newStore(t)
	srv := addServer(t, s, "crm", "", "")
	states := func() string {
		tools, err := s.Tools(ctx, "crm", "")
		must(t, err)
		out := ""
		for _, x := range tools {
			out += x.Name + "=" + x.State + " "
		}
		return strings.TrimSpace(out)
	}
	expect := func(step, want string) {
		t.Helper()
		if got := states(); got != want {
			t.Fatalf("%s: %s, want %s", step, got, want)
		}
	}
	changed := Tool{Name: "a", Definition: json.RawMessage(`{"name":"a","description":"new"}`)}

	must(t, s.SyncTools(ctx, srv.ID, nil))
	must(t, s.SyncTools(ctx, srv.ID, []Tool{tool("a")}))
	expect("after an empty first list", "a=new")
	tools, _ := s.Tools(ctx, "crm", "")
	must(t, s.ApproveTool(ctx, srv.ID, "a", tools[0].Hash))
	expect("approved", "a=approved")
	must(t, s.SyncTools(ctx, srv.ID, []Tool{changed}))
	expect("changed", "a=changed")
	must(t, s.SyncTools(ctx, srv.ID, []Tool{tool("a")}))
	expect("changed back to what was approved", "a=approved")
	must(t, s.SyncTools(ctx, srv.ID, nil))
	expect("withdrawn", "")
	must(t, s.SyncTools(ctx, srv.ID, []Tool{tool("a")}))
	expect("withdrawn and listed again", "a=new")
	if err := s.ApproveTool(ctx, srv.ID, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approve missing = %v", err)
	}
}

func TestCallLogPagingPruningAndStats(t *testing.T) {
	s := newStore(t)
	log := func(age time.Duration, status string, ms int64) {
		must(t, s.LogCall(ctx, Call{At: time.Now().Add(-age), Agent: "a", Server: "crm", Tool: "t", Status: status, LatencyMS: ms}))
	}
	log(48*time.Hour, CallOK, 9999)
	for i := int64(1); i <= 100; i++ {
		log(0, CallOK, i)
	}
	log(0, CallToolError, 50)
	log(0, CallDenied, 0)
	log(0, CallRateLimited, 0)

	page, err := s.Calls(ctx, CallFilter{Limit: 60})
	must(t, err)
	seen := len(page)
	for len(page) > 0 {
		last := page[len(page)-1].ID
		page, err = s.Calls(ctx, CallFilter{Limit: 60, Before: last})
		must(t, err)
		if len(page) > 0 && page[0].ID != last-1 {
			t.Fatalf("page after %d starts at %d", last, page[0].ID)
		}
		seen += len(page)
	}
	if seen != 104 {
		t.Fatalf("paged through %d calls, want 104", seen)
	}

	st, err := s.Stats(ctx)
	must(t, err)
	if st.Calls24h != 103 || st.Failed24h != 1 || st.Blocked24h != 2 {
		t.Errorf("stats = %+v", st)
	}
	if st.P95LatencyMS24h < 94 || st.P95LatencyMS24h > 96 {
		t.Errorf("p95 = %d, want about 95", st.P95LatencyMS24h)
	}

	must(t, s.PruneCalls(ctx, time.Now().Add(-24*time.Hour)))
	if left, _ := s.Calls(ctx, CallFilter{Limit: 1000}); len(left) != 103 {
		t.Fatalf("%d calls after pruning, want 103", len(left))
	}
}

func TestDatabaseFromAnOlderVersionIsUpgraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s := open(t, path, keyA)
	_, err := s.db.Exec(`ALTER TABLE approvals DROP COLUMN decided_by; DROP TABLE admins; DROP TABLE audit`) // as in 0.2.0
	must(t, err)
	s.Close()
	s = open(t, path, keyA)
	a, srv, refund := approvalFixture(t, s)
	id, _, _, err := s.ClaimApproval(ctx, a.ID, srv.ID, refund, []byte(`{}`), time.Hour)
	must(t, err)
	decide(t, s, id, time.Hour)
	_, err = s.CreateAdmin(ctx, "ada", RoleViewer)
	must(t, err)
	must(t, s.LogChange(ctx, "ada", "x", "y"))
}
