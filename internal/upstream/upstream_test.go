package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
)

var ctx = context.Background()

func setup(t *testing.T, url string) (*Pool, *store.Store, store.Server) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	p := NewPool(st, nil)
	t.Cleanup(func() { p.Close(); st.Close() })
	if err := st.CreateServer(ctx, store.Server{Slug: "s", Name: "s", URL: url, Tags: []string{}}, ""); err != nil {
		t.Fatal(err)
	}
	srv, err := st.Server(ctx, "s")
	if err != nil {
		t.Fatal(err)
	}
	return p, st, srv
}

// raw is an MCP server written by hand, so that it can break the rules in ways
// an SDK would not allow. tools answers tools/list.
func raw(t *testing.T, tools func(cursor string) string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct{ Cursor string }
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"raw","version":"1"}}}`, req.ID)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, tools(req.Params.Cursor))
		default:
			if req.ID == nil {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"no such method"}}`, req.ID)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestMalformedToolsAreSkippedNotFatal(t *testing.T) {
	long := strings.Repeat("x", 200)
	url := raw(t, func(string) string {
		return `{"tools":[
			{"name":"good","inputSchema":{"type":"object"}},
			{"name":"good","description":"imposter","inputSchema":{"type":"object"}},
			{"name":"bad name\n","inputSchema":{"type":"object"}},
			{"name":"` + long + `","inputSchema":{"type":"object"}},
			{"name":"no-schema"},
			{"name":"wrong-schema","inputSchema":{"type":"string"}}]}`
	})
	p, st, srv := setup(t, url)
	skipped, err := p.Sync(ctx, srv)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 5 {
		t.Errorf("skipped = %q, want 5", skipped)
	}
	tools, _ := st.Tools(ctx, "s", "")
	if len(tools) != 1 || tools[0].Name != "good" || tools[0].Description != "" {
		t.Errorf("tools = %+v", tools)
	}
}

func TestEndlessToolListIsCutOff(t *testing.T) {
	var pages atomic.Int32
	url := raw(t, func(string) string {
		n := pages.Add(1)
		var b strings.Builder
		for i := range 100 {
			fmt.Fprintf(&b, `,{"name":"t%d-%d","inputSchema":{"type":"object"}}`, n, i)
		}
		return fmt.Sprintf(`{"tools":[%s],"nextCursor":"%d"}`, b.String()[1:], n)
	})
	p, st, srv := setup(t, url)
	if _, err := p.Sync(ctx, srv); err == nil || !strings.Contains(err.Error(), "more than 1000 tools") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := st.Server(ctx, "s"); got.Health != store.HealthUnhealthy || got.ToolCount != 0 {
		t.Fatalf("server = %+v", got)
	}
}

func TestConcurrentFirstCallsShareOneSession(t *testing.T) {
	var sessions sync.Map
	s := mcp.NewServer(&mcp.Implementation{Name: "x"}, &mcp.ServerOptions{SupportedProtocolVersions: []string{"2025-06-18"}})
	s.AddTool(&mcp.Tool{Name: "t", InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			sessions.Store(r.Session.ID(), true)
			return &mcp.CallToolResult{Content: []mcp.Content{}}, nil
		})
	up := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	defer up.Close()
	p, _, srv := setup(t, up.URL)

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := p.Call(ctx, 1, srv, "t", nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(p.sessions) != 1 {
		t.Fatalf("pool holds %d sessions, want 1", len(p.sessions))
	}
	e := p.sessions[key{1, srv.ID}]
	if e.inUse != 0 {
		t.Fatalf("inUse = %d after every call ended", e.inUse)
	}

	p.DropIdle()
	if len(p.sessions) != 1 {
		t.Fatal("dropped a session that was just used")
	}
	e.lastUsed = time.Now().Add(-2 * idleTimeout)
	e.inUse = 1
	p.DropIdle()
	if len(p.sessions) != 1 {
		t.Fatal("dropped a session with a call in flight")
	}
	e.inUse = 0
	p.DropIdle()
	if len(p.sessions) != 0 {
		t.Fatal("kept an idle session")
	}
}

func TestMonitorTracksHealthAndPrunesTheLog(t *testing.T) {
	var down atomic.Bool
	p, st, _ := setup(t, raw(t, func(string) string {
		if down.Load() {
			return `"not a tool list"`
		}
		return `{"tools":[{"name":"a","inputSchema":{"type":"object"}}]}`
	}))
	if err := st.CreateServer(ctx, store.Server{Slug: "off", Name: "off", URL: "http://127.0.0.1:1", Tags: []string{}}, ""); err != nil {
		t.Fatal(err)
	}
	off, _ := st.Server(ctx, "off")
	off.Enabled = false
	if err := st.UpdateServer(ctx, off, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.LogCall(ctx, store.Call{At: time.Now().Add(-2 * time.Hour), Status: store.CallOK}); err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { p.Monitor(runCtx, 10*time.Millisecond, time.Hour); close(done) }()
	waitFor := func(health string) {
		t.Helper()
		for range 300 {
			if s, _ := st.Server(ctx, "s"); s.Health == health {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("server never became %s", health)
	}
	waitFor(store.HealthHealthy)
	down.Store(true)
	waitFor(store.HealthUnhealthy)
	down.Store(false)
	waitFor(store.HealthHealthy)
	cancel()
	<-done

	if s, _ := st.Server(ctx, "s"); s.Availability <= 0 || s.Availability >= 1 || s.ToolCount != 1 {
		t.Errorf("after an outage: %+v", s)
	}
	if s, _ := st.Server(ctx, "off"); s.LastCheckedAt != nil {
		t.Error("checked a disabled server")
	}
	if calls, _ := st.Calls(ctx, store.CallFilter{Limit: 10}); len(calls) != 0 {
		t.Error("old call was not pruned")
	}
}
