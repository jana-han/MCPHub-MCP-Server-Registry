// Package upstream connects the hub to registered MCP servers.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/notify"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/version"
)

const (
	syncTimeout  = 20 * time.Second
	idleTimeout  = 10 * time.Minute
	maxTools     = 1000     // per server
	maxJSONBytes = 32 << 20 // per response
)

// Pool keeps one session per agent and server. Sessions are never shared
// between agents, because a server may keep state in them.
type Pool struct {
	store    *store.Store
	notifier *notify.Notifier
	client   *mcp.Client
	base     http.RoundTripper

	mu       sync.Mutex
	sessions map[key]*entry

	oauth oauthState
}

type key struct{ agentID, serverID int64 }

type entry struct {
	session  *mcp.ClientSession
	target   target
	lastUsed time.Time
	inUse    int
}

// target is everything that identifies a connection. A session made for an
// older target is not reused.
type target struct {
	url, header, value string
	connectedAt        int64 // the OAuth sign-in; its tokens change, the session stays
}

func NewPool(st *store.Store, notifier *notify.Notifier) *Pool {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.MaxIdleConnsPerHost = 32
	return &Pool{
		store:    st,
		notifier: notifier,
		client: mcp.NewClient(&mcp.Implementation{Name: "mcphub", Version: version.String()}, &mcp.ClientOptions{
			// The hub has no user to ask and no model to sample from.
			Capabilities:   &mcp.ClientCapabilities{},
			MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		}),
		base:     base,
		sessions: map[key]*entry{},
		oauth:    oauthState{pending: map[string]*signIn{}},
	}
}

func (p *Pool) target(srv store.Server) (target, error) {
	header, value, err := p.store.Credential(srv)
	return target{srv.URL, header, value, srv.ConnectedAt}, err
}

func (p *Pool) connect(ctx context.Context, srv store.Server, t target) (*mcp.ClientSession, error) {
	return p.client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: t.url,
		HTTPClient: &http.Client{
			Transport: &authTransport{pool: p, srv: srv, header: t.header, value: t.value},
			// Never follow redirects: that would hand the credential to
			// whatever host the server names.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		DisableStandaloneSSE: true,
	}, nil)
}

type authTransport struct {
	pool          *Pool
	srv           store.Server
	header, value string
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	header, value, token := t.header, t.value, ""
	if t.srv.OAuth {
		var err error
		if token, err = t.pool.accessToken(req.Context(), t.srv); err != nil {
			return nil, err
		}
		header, value = "Authorization", "Bearer "+token
	}
	if header != "" {
		req = req.Clone(req.Context())
		req.Header.Set(header, value)
	}
	res, err := t.pool.base.RoundTrip(req)
	if err == nil && token != "" && res.StatusCode == http.StatusUnauthorized {
		t.pool.rejected(context.WithoutCancel(req.Context()), t.srv, token)
	}
	// The SDK bounds event streams itself.
	if err == nil && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		res.Body = http.MaxBytesReader(nil, res.Body, maxJSONBytes)
	}
	return res, err
}

func (p *Pool) acquire(ctx context.Context, k key, srv store.Server) (*entry, error) {
	t, err := p.target(srv)
	if err != nil {
		return nil, err
	}
	if srv.OAuth {
		// Before an open session is used, so that a failure here is known to
		// have run nothing.
		if _, err := p.accessToken(ctx, srv); err != nil {
			return nil, err
		}
	}
	p.mu.Lock()
	if e := p.sessions[k]; e != nil && e.target == t {
		e.inUse++
		p.mu.Unlock()
		return e, nil
	}
	p.mu.Unlock()

	session, err := p.connect(ctx, srv, t)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.sessions[k]; e != nil {
		if e.target == t { // another call connected first
			go session.Close()
			e.inUse++
			return e, nil
		}
		go e.session.Close()
	}
	e := &entry{session: session, target: t, inUse: 1}
	p.sessions[k] = e
	return e, nil
}

func (p *Pool) release(e *entry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e.inUse--
	e.lastUsed = time.Now()
}

func (p *Pool) drop(match func(key, *entry) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, e := range p.sessions {
		if match(k, e) {
			delete(p.sessions, k)
			go e.session.Close()
		}
	}
}

// DropServer closes every session to a server, cutting off calls in flight.
func (p *Pool) DropServer(id int64) { p.drop(func(k key, _ *entry) bool { return k.serverID == id }) }

// DropAgent closes every session held for an agent, cutting off calls in flight.
func (p *Pool) DropAgent(id int64) { p.drop(func(k key, _ *entry) bool { return k.agentID == id }) }

// DropIdle closes sessions that have not been used for a while.
func (p *Pool) DropIdle() {
	p.drop(func(_ key, e *entry) bool { return e.inUse == 0 && time.Since(e.lastUsed) > idleTimeout })
}

func (p *Pool) Close() {
	p.drop(func(key, *entry) bool { return true })
	p.oauth.mu.Lock()
	defer p.oauth.mu.Unlock()
	for _, s := range p.oauth.pending {
		s.cancel()
	}
}

// Call runs one tool. It never repeats a call that may have reached the tool,
// since that could repeat a refund or an email. The one retry is for a session
// the server has forgotten, which it rejects before running anything.
func (p *Pool) Call(ctx context.Context, agentID int64, srv store.Server, tool string, args json.RawMessage) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{Name: tool}
	if len(args) > 0 {
		params.Arguments = args
	}
	k := key{agentID, srv.ID}
	for attempt := 0; ; attempt++ {
		e, err := p.acquire(ctx, k, srv)
		if err != nil {
			return nil, &ConnectError{err}
		}
		res, err := e.session.CallTool(ctx, params)
		p.release(e)
		if err == nil {
			if res.NeedsInput() {
				return nil, errors.New("the tool asked for interactive input, which MCPHub does not support")
			}
			return res, nil
		}
		if _, answered := AsProtocolError(err); answered || ctx.Err() != nil {
			return nil, err // the session itself is still good
		}
		p.drop(func(_ key, cur *entry) bool { return cur == e })
		if attempt > 0 || !errors.Is(err, mcp.ErrSessionMissing) {
			return nil, err
		}
	}
}

// ConnectError means the server could not be reached, so the tool did not run.
type ConnectError struct{ Err error }

func (e *ConnectError) Error() string { return "connect: " + e.Err.Error() }
func (e *ConnectError) Unwrap() error { return e.Err }

// Sync connects to a server, stores the tools it lists and records its health.
// skipped describes tools the hub cannot offer to agents.
func (p *Pool) Sync(ctx context.Context, srv store.Server) (skipped []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	start := time.Now()
	tools, skipped, err := p.listTools(ctx, srv)
	// Record the result even when the check used up its own deadline.
	rec := context.WithoutCancel(ctx)
	if recErr := p.store.RecordCheck(rec, srv.ID, time.Since(start), err); recErr != nil {
		return nil, recErr
	}
	if err != nil {
		if srv.Health == store.HealthHealthy {
			p.notifier.Send(notify.Message{Event: notify.ServerUnhealthy, Server: srv.Slug,
				Text: fmt.Sprintf("%s stopped answering. Agents cannot use its tools.", srv.Slug)})
		}
		return nil, err
	}
	if err := p.store.SyncTools(rec, srv.ID, tools); err != nil {
		return skipped, err
	}
	if now, err := p.store.Server(rec, srv.Slug); err == nil && now.ReviewCount > srv.ReviewCount {
		p.notifier.Send(notify.Message{Event: notify.ToolsToReview, Server: srv.Slug,
			Text: fmt.Sprintf("%s has new or changed tools. They are blocked until an admin reviews them (%d waiting).", srv.Slug, now.ReviewCount)})
	}
	return skipped, nil
}

func (p *Pool) listTools(ctx context.Context, srv store.Server) (tools []store.Tool, skipped []string, err error) {
	t, err := p.target(srv)
	if err != nil {
		return nil, nil, err
	}
	session, err := p.connect(ctx, srv, t)
	if err != nil {
		return nil, nil, err
	}
	defer session.Close()
	if caps := session.InitializeResult().Capabilities; caps == nil || caps.Tools == nil {
		return nil, nil, nil
	}
	seen := map[string]bool{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, nil, err
		}
		if len(tools)+len(skipped) >= maxTools {
			return nil, nil, fmt.Errorf("server lists more than %d tools", maxTools)
		}
		if seen[tool.Name] {
			skipped = append(skipped, fmt.Sprintf("%q: listed twice", tool.Name))
			continue
		}
		seen[tool.Name] = true
		tool.Meta = nil // not part of what an agent is shown
		if err := usable(srv.Slug, tool); err != nil {
			skipped = append(skipped, fmt.Sprintf("%q: %v", tool.Name, err))
			continue
		}
		def, err := json.Marshal(tool)
		if err != nil {
			return nil, nil, err
		}
		tools = append(tools, store.Tool{Name: tool.Name, Description: tool.Description, Definition: def})
	}
	return tools, skipped, nil
}

var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// usable reports why the gateway could not re-publish a tool. The SDK panics on
// definitions it rejects, so they are tried here, once, rather than per request.
func usable(slug string, tool *mcp.Tool) (err error) {
	if !toolName.MatchString(tool.Name) || len(ToolName(slug, tool.Name)) > 128 {
		return errors.New("invalid or too long name")
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("invalid definition: %v", r)
		}
	}()
	mcp.NewServer(&mcp.Implementation{Name: "check"}, nil).AddTool(tool, nil)
	return nil
}

// ToolName is the name agents see. Slugs hold no underscores, so the first "__"
// always marks the end of the slug.
func ToolName(slug, tool string) string { return slug + "__" + tool }

// Monitor checks every enabled server now and then once per interval.
func (p *Pool) Monitor(ctx context.Context, interval, logRetention time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		p.checkAll(ctx)
		p.DropIdle()
		if err := p.store.PruneCalls(ctx, time.Now().Add(-logRetention)); err != nil && ctx.Err() == nil {
			slog.Error("prune call log", "err", err)
		}
		if err := p.store.PruneApprovals(ctx); err != nil && ctx.Err() == nil {
			slog.Error("prune approvals", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (p *Pool) checkAll(ctx context.Context) {
	servers, err := p.store.Servers(ctx, "")
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("list servers", "err", err)
		}
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, srv := range servers {
		if !srv.Enabled {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			skipped, err := p.Sync(ctx, srv)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Warn("health check failed", "server", srv.Slug, "err", err)
			}
			for _, s := range skipped {
				slog.Warn("tool skipped", "server", srv.Slug, "tool", s)
			}
		})
	}
	wg.Wait()
}

// AsProtocolError reports whether the server itself answered with a JSON-RPC
// error, as opposed to the connection failing.
func AsProtocolError(err error) (*jsonrpc.Error, bool) {
	var e *jsonrpc.Error
	ok := errors.As(err, &e)
	return e, ok
}
