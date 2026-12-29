// Package gateway is the data plane: one MCP endpoint that shows each agent the
// tools it has been granted and forwards its calls.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/upstream"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/version"
)

type Gateway struct {
	store       *store.Store
	pool        *upstream.Pool
	callTimeout time.Duration
	schemas     *mcp.SchemaCache

	mu       sync.Mutex
	limiters map[int64]*rate.Limiter // by agent ID
}

type agentKey struct{}

// Handler serves MCP over streamable HTTP. It is stateless: the agent's key and
// grants are read again on every request, so a revocation applies to the next
// one and any replica could answer it.
func Handler(st *store.Store, pool *upstream.Pool, callTimeout time.Duration) http.Handler {
	g := &Gateway{store: st, pool: pool, callTimeout: callTimeout, schemas: mcp.NewSchemaCache(),
		limiters: map[int64]*rate.Limiter{}}
	h := mcp.NewStreamableHTTPHandler(g.serverFor, &mcp.StreamableHTTPOptions{
		Stateless: true,
		// Every request carries a bearer key, so DNS rebinding gains nothing,
		// and the check would break a reverse proxy on the same host.
		DisableLocalhostProtection:   true,
		PropagateRequestCancellation: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || key == "" {
			unauthorized(w)
			return
		}
		agent, err := st.AgentByKey(r.Context(), key)
		if errors.Is(err, store.ErrNotFound) {
			unauthorized(w)
			return
		}
		if err != nil {
			slog.Error("look up agent", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), agentKey{}, agent)))
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "missing or invalid agent API key", http.StatusUnauthorized)
}

// serverFor builds the MCP server one agent sees for one request.
func (g *Gateway) serverFor(r *http.Request) *mcp.Server {
	agent := r.Context().Value(agentKey{}).(store.Agent)
	tools, err := g.store.PermittedTools(r.Context(), agent.ID)
	if err != nil {
		slog.Error("list permitted tools", "agent", agent.Name, "err", err)
		return nil
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "mcphub", Version: version.String()}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		SchemaCache:  g.schemas,
		// Tool lists differ per agent and must not be cached for another.
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
			c.CacheScope, c.TTLMs = "private", 0
		},
	})
	permitted := make(map[string]bool, len(tools))
	for _, t := range tools {
		var def mcp.Tool
		if err := json.Unmarshal(t.Definition, &def); err != nil {
			slog.Error("stored tool definition", "server", t.Server, "tool", t.Name, "err", err)
			continue
		}
		def.Name = upstream.ToolName(t.Server, t.Name)
		permitted[def.Name] = true
		s.AddTool(&def, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return g.call(ctx, agent, t, req.Params.Arguments)
		})
	}
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if !ok {
				return next(ctx, method, req)
			}
			server, tool, _ := strings.Cut(call.Params.Name, "__")
			entry := store.Call{At: time.Now(), Agent: agent.Name, Server: clip(server), Tool: clip(tool)}
			if wait := g.throttle(agent); wait > 0 {
				entry.Status = store.CallRateLimited
				g.log(ctx, entry)
				return failure("Rate limit of %d calls per minute reached. Retry in %d seconds.",
					agent.RatePerMinute, int(math.Ceil(wait.Seconds()))), nil
			}
			if !permitted[call.Params.Name] {
				entry.Status = store.CallDenied
				g.log(ctx, entry)
				// Same answer whether or not the tool exists.
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams,
					Message: fmt.Sprintf("unknown tool %q", call.Params.Name)}
			}
			return next(ctx, method, req)
		}
	})
	return s
}

// throttle takes one call from the agent's allowance. A positive result is how
// long to wait for the next one.
func (g *Gateway) throttle(a store.Agent) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.limiters[a.ID]
	if l == nil {
		l = rate.NewLimiter(rate.Limit(float64(a.RatePerMinute)/60), a.RatePerMinute)
		g.limiters[a.ID] = l
	}
	r := l.Reserve()
	wait := r.Delay()
	if wait > 0 {
		r.Cancel()
	}
	return wait
}

func (g *Gateway) call(ctx context.Context, agent store.Agent, t store.Tool, args json.RawMessage) (*mcp.CallToolResult, error) {
	start := time.Now()
	entry := store.Call{At: start, Agent: agent.Name, Server: t.Server, Tool: t.Name, Status: store.CallOK}
	defer func() {
		entry.LatencyMS = time.Since(start).Milliseconds()
		g.log(ctx, entry)
	}()

	srv, err := g.store.Server(ctx, t.Server)
	if err != nil {
		entry.Status, entry.Error = store.CallUpstreamError, err.Error()
		return failure("%s is not available. The tool did not run.", t.Server), nil
	}
	callCtx, cancel := context.WithTimeout(ctx, g.callTimeout)
	defer cancel()
	res, err := g.pool.Call(callCtx, agent.ID, srv, t.Name, args)
	if err == nil {
		if res.IsError {
			entry.Status = store.CallToolError
		}
		return res, nil
	}

	// The log gets the full error. The agent gets no internal addresses, but
	// is told whether the tool may have run, which decides if a retry is safe.
	entry.Status, entry.Error = store.CallUpstreamError, err.Error()
	var connectErr *upstream.ConnectError
	if errors.As(err, &connectErr) {
		return failure("Could not connect to %s. The tool did not run.", t.Server), nil
	}
	if perr, ok := upstream.AsProtocolError(err); ok {
		entry.Status = store.CallToolError
		return failure("%s rejected the call: %s", t.Server, perr.Message), nil
	}
	if callCtx.Err() != nil {
		return failure("%s did not answer in time. The tool may still have run: check before retrying.", t.Server), nil
	}
	return failure("The call to %s failed. The tool may have run: check before retrying.", t.Server), nil
}

func (g *Gateway) log(ctx context.Context, c store.Call) {
	// The caller hanging up must not lose the record.
	if err := g.store.LogCall(context.WithoutCancel(ctx), c); err != nil {
		slog.Error("log call", "agent", c.Agent, "server", c.Server, "tool", c.Tool, "status", c.Status, "err", err)
	}
}

func failure(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}}}
}

// clip bounds names the agent made up before they are logged.
func clip(s string) string {
	if len(s) > 128 {
		return strings.ToValidUTF8(s[:128], "")
	}
	return s
}
