// Package api is the control plane: the admin REST API.
package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/registry"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/upstream"
)

// root is the name shown for whoever holds MCPHUB_ADMIN_TOKEN.
const root = "root"

const (
	defaultRate = 60
	maxRate     = 100_000
	maxBody     = 1 << 20
)

type api struct {
	store       *store.Store
	pool        *upstream.Pool
	registry    *registry.Client
	publicURL   string
	approvalTTL time.Duration
}

// request is who is calling, and what the change log should say they changed.
type request struct {
	admin  store.Admin
	target string
}

type requestKey struct{}

func from(r *http.Request) *request { return r.Context().Value(requestKey{}).(*request) }

// CallbackPath is where OAuth providers send the admin back to.
const CallbackPath = "/oauth/callback"

// Handler serves /api/ and CallbackPath. Every /api/ route needs adminToken or the token of a named
// admin whose role allows it.
func Handler(st *store.Store, pool *upstream.Pool, reg *registry.Client, adminToken, publicURL string, approvalTTL time.Duration) http.Handler {
	a := &api{st, pool, reg, publicURL, approvalTTL}
	mux := http.NewServeMux()
	// An action names a change for the log; reads have none.
	handle := func(pattern string, role store.Role, action string, fn func(*http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			req := from(r)
			if !req.admin.Role.Includes(role) {
				respond(w, r, nil, forbidden(role, req.admin.Role))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			v, err := fn(r)
			if action != "" && err == nil {
				if err := st.LogChange(context.WithoutCancel(r.Context()), req.admin.Name, action, req.target); err != nil {
					slog.Error("log change", "admin", req.admin.Name, "action", action, "target", req.target, "err", err)
				}
			}
			respond(w, r, v, err)
		})
	}
	view := func(pattern string, fn func(*http.Request) (any, error)) { handle(pattern, store.RoleViewer, "", fn) }
	change := func(pattern, action string, fn func(*http.Request) (any, error)) {
		handle(pattern, store.RoleAdmin, action, fn)
	}
	view("GET /api/me", func(r *http.Request) (any, error) { return from(r).admin, nil })
	view("GET /api/stats", func(r *http.Request) (any, error) { return a.store.Stats(r.Context()) })
	view("GET /api/servers", func(r *http.Request) (any, error) {
		return a.store.Servers(r.Context(), r.FormValue("q"))
	})
	change("POST /api/servers", "register server", a.createServer)
	view("GET /api/servers/{server}", func(r *http.Request) (any, error) { return a.server(r) })
	change("PATCH /api/servers/{server}", "change server", a.updateServer)
	change("DELETE /api/servers/{server}", "delete server", a.deleteServer)
	change("POST /api/servers/{server}/sync", "sync server", a.syncServer)
	mux.HandleFunc("POST /api/servers/{server}/oauth", a.startSignIn)
	change("DELETE /api/servers/{server}/oauth", "sign out of server", a.signOut)
	change("POST /api/servers/{server}/tools/{tool}/approve", "approve tool definition", a.approveTool)
	change("PATCH /api/servers/{server}/tools/{tool}", "require approval", a.updateTool)
	view("GET /api/tools", func(r *http.Request) (any, error) {
		return a.store.Tools(r.Context(), r.FormValue("server"), r.FormValue("q"))
	})
	handle("GET /api/registry", store.RoleAdmin, "", func(r *http.Request) (any, error) {
		page, err := a.registry.Search(r.Context(), r.FormValue("q"), r.FormValue("cursor"))
		if err != nil {
			return nil, &apiError{http.StatusBadGateway, "could not search the registry: " + err.Error()}
		}
		return page, nil
	})
	view("GET /api/agents", func(r *http.Request) (any, error) { return a.store.Agents(r.Context()) })
	change("POST /api/agents", "create agent", a.createAgent)
	view("GET /api/agents/{agent}", func(r *http.Request) (any, error) { return a.agent(r) })
	change("DELETE /api/agents/{agent}", "delete agent", a.deleteAgent)
	change("POST /api/agents/{agent}/rotate-key", "replace agent key", a.rotateKey)
	change("PUT /api/agents/{agent}/grants/{server}", "set grants", a.setGrants)
	handle("GET /api/approvals", store.RoleApprover, "", func(r *http.Request) (any, error) { return a.store.Approvals(r.Context()) })
	handle("POST /api/approvals/{id}/approve", store.RoleApprover, "approve call", func(r *http.Request) (any, error) { return nil, a.decide(r, true) })
	handle("POST /api/approvals/{id}/reject", store.RoleApprover, "reject call", func(r *http.Request) (any, error) { return nil, a.decide(r, false) })
	view("GET /api/calls", a.calls)
	handle("GET /api/admins", store.RoleAdmin, "", func(r *http.Request) (any, error) { return a.store.Admins(r.Context()) })
	change("POST /api/admins", "create admin", a.createAdmin)
	change("DELETE /api/admins/{admin}", "delete admin", a.deleteAdmin)
	handle("GET /api/changes", store.RoleAdmin, "", a.changes)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		respond(w, r, nil, &apiError{http.StatusNotFound, "no such endpoint"})
	})

	want := sha256.Sum256([]byte(adminToken))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == CallbackPath {
			a.finishSignIn(w, r)
			return
		}
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		got := sha256.Sum256([]byte(token))
		admin, err := store.Admin{Name: root, Role: store.RoleAdmin}, error(nil)
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			admin, err = st.AdminByToken(r.Context(), token)
		}
		if !strings.EqualFold(scheme, "Bearer") || errors.Is(err, store.ErrNotFound) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			err = &apiError{http.StatusUnauthorized, "missing or invalid admin token"}
		}
		if err != nil {
			respond(w, r, nil, err)
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, &request{admin: admin})))
	})
}

type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &apiError{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

func forbidden(need, have store.Role) error {
	return &apiError{http.StatusForbidden, fmt.Sprintf("this needs the %s role; yours is %s", need, have)}
}

func respond(w http.ResponseWriter, r *http.Request, v any, err error) {
	status := http.StatusOK
	if err != nil {
		var ae *apiError
		switch {
		case errors.As(err, &ae):
			status = ae.status
		case errors.Is(err, store.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrStale), errors.Is(err, store.ErrDecided):
			status = http.StatusConflict
		default:
			slog.Error("api", "method", r.Method, "path", r.URL.Path, "err", err)
			status, err = http.StatusInternalServerError, errors.New("internal error")
		}
		v = map[string]string{"error": err.Error()}
	}
	w.Header().Set("Cache-Control", "no-store")
	if v == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields() // a misspelt field must not be ignored
	if err := d.Decode(v); err != nil {
		return badRequest("invalid request body: %v", err)
	}
	return nil
}

func (a *api) server(r *http.Request) (store.Server, error) {
	from(r).target = r.PathValue("server")
	return a.store.Server(r.Context(), r.PathValue("server"))
}

func (a *api) agent(r *http.Request) (store.Agent, error) {
	from(r).target = r.PathValue("agent")
	return a.store.Agent(r.Context(), r.PathValue("agent"))
}

type authInput struct {
	Header string `json:"header"`
	Value  string `json:"value"`
}

type serverInput struct {
	Slug        *string    `json:"slug"`
	Name        *string    `json:"name"`
	Description *string    `json:"description"`
	URL         *string    `json:"url"`
	Tags        *[]string  `json:"tags"`
	Auth        *authInput `json:"auth"` // an empty header removes the credential
	Enabled     *bool      `json:"enabled"`
}

// fields names what an update sets, for the change log. Values are left out, as
// one of them is a credential.
func (in serverInput) fields() []string {
	out := []string{}
	for _, f := range []struct {
		name string
		set  bool
	}{{"name", in.Name != nil}, {"description", in.Description != nil}, {"url", in.URL != nil},
		{"tags", in.Tags != nil}, {"auth", in.Auth != nil}, {"enabled", in.Enabled != nil}} {
		if f.set {
			out = append(out, f.name)
		}
	}
	if in.Enabled != nil && !*in.Enabled {
		out[len(out)-1] = "disabled"
	}
	return out
}

// serverResult is a server plus the outcome of the sync that followed a change.
type serverResult struct {
	store.Server
	SkippedTools []string `json:"skippedTools,omitempty"`
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

func (in serverInput) applyTo(srv *store.Server) error {
	set := func(dst, src *string) {
		if src != nil {
			*dst = strings.TrimSpace(*src)
		}
	}
	oldOrigin := origin(srv.URL)
	set(&srv.Name, in.Name)
	set(&srv.Description, in.Description)
	set(&srv.URL, in.URL)
	if in.Tags != nil {
		srv.Tags = *in.Tags
	}
	if srv.Tags == nil {
		srv.Tags = []string{}
	}
	if in.Enabled != nil {
		srv.Enabled = *in.Enabled
	}
	if strings.ContainsAny(srv.URL, "{}") {
		return badRequest("fill in the {placeholders} in the url")
	}
	u, err := url.Parse(srv.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return badRequest("url must be an absolute http or https URL")
	}
	if u.User != nil {
		return badRequest("put credentials in auth, not in the url: the url is shown to every admin")
	}
	if srv.AuthHeader != "" && in.Auth == nil && origin(srv.URL) != oldOrigin {
		return badRequest("the new url is on another host: send auth again to confirm the credential may go there")
	}
	if in.Auth != nil {
		h := in.Auth
		if h.Header == "" && h.Value != "" {
			return badRequest("auth.header is required with auth.value")
		}
		if h.Header != "" && (!httpguts.ValidHeaderFieldName(h.Header) || h.Value == "" || !httpguts.ValidHeaderFieldValue(h.Value)) {
			return badRequest("auth needs a valid header name and value")
		}
		srv.AuthHeader = h.Header
	}
	return nil
}

func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func (a *api) createServer(r *http.Request) (any, error) {
	var in serverInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Slug == nil || !slugPattern.MatchString(*in.Slug) {
		return nil, badRequest("slug must be 1 to 32 lowercase letters, digits or hyphens")
	}
	if in.Enabled != nil {
		return nil, badRequest("enabled can only be set on an existing server")
	}
	from(r).target = *in.Slug
	srv := store.Server{Slug: *in.Slug, Name: *in.Slug}
	if err := in.applyTo(&srv); err != nil {
		return nil, err
	}
	value := ""
	if in.Auth != nil {
		value = in.Auth.Value
	}
	if err := a.store.CreateServer(r.Context(), srv, value); err != nil {
		return nil, err
	}
	return a.sync(r.Context(), srv.Slug)
}

func (a *api) updateServer(r *http.Request) (any, error) {
	var in serverInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Slug != nil {
		return nil, badRequest("slug cannot be changed: agents use it in tool names")
	}
	srv, err := a.server(r)
	if err != nil {
		return nil, err
	}
	if err := in.applyTo(&srv); err != nil {
		return nil, err
	}
	var value *string
	if in.Auth != nil {
		value = &in.Auth.Value
	}
	if err := a.store.UpdateServer(r.Context(), srv, value); err != nil {
		return nil, err
	}
	defer func() { from(r).target = fmt.Sprintf("%s: %s", srv.Slug, strings.Join(in.fields(), ", ")) }()
	if !srv.Enabled {
		a.pool.DropServer(srv.ID)
		return a.server(r)
	}
	if in.URL != nil || in.Auth != nil || in.Enabled != nil {
		return a.sync(r.Context(), srv.Slug)
	}
	return a.server(r)
}

func (a *api) deleteServer(r *http.Request) (any, error) {
	srv, err := a.server(r)
	if err != nil {
		return nil, err
	}
	if err := a.store.DeleteServer(r.Context(), srv.ID); err != nil {
		return nil, err
	}
	a.pool.DropServer(srv.ID)
	return nil, nil
}

func (a *api) syncServer(r *http.Request) (any, error) {
	from(r).target = r.PathValue("server")
	return a.sync(r.Context(), r.PathValue("server"))
}

// sync reports an unreachable server in its health fields, not as an API error:
// a server may be registered before it is running.
func (a *api) sync(ctx context.Context, slug string) (any, error) {
	srv, err := a.store.Server(ctx, slug)
	if err != nil {
		return nil, err
	}
	skipped, syncErr := a.pool.Sync(ctx, srv)
	if srv, err = a.store.Server(ctx, slug); err != nil {
		return nil, err
	}
	if syncErr != nil && srv.Health == store.HealthHealthy {
		return nil, syncErr // the server was fine; saving its tools was not
	}
	return serverResult{srv, skipped}, nil
}

func (a *api) approveTool(r *http.Request) (any, error) {
	var in struct {
		Hash string `json:"hash"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	srv, err := a.server(r)
	if err != nil {
		return nil, err
	}
	from(r).target = upstream.ToolName(srv.Slug, r.PathValue("tool"))
	return nil, a.store.ApproveTool(r.Context(), srv.ID, r.PathValue("tool"), in.Hash)
}

func (a *api) updateTool(r *http.Request) (any, error) {
	var in struct {
		RequiresApproval *bool `json:"requiresApproval"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.RequiresApproval == nil {
		return nil, badRequest("requiresApproval is required")
	}
	srv, err := a.server(r)
	if err != nil {
		return nil, err
	}
	from(r).target = fmt.Sprintf("%s: %t", upstream.ToolName(srv.Slug, r.PathValue("tool")), *in.RequiresApproval)
	return nil, a.store.SetGuarded(r.Context(), srv.ID, r.PathValue("tool"), *in.RequiresApproval)
}

func (a *api) decide(r *http.Request, approve bool) error {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return badRequest("the approval id must be a number")
	}
	from(r).target, err = a.store.Decide(r.Context(), id, approve, from(r).admin.Name, a.approvalTTL)
	return err
}

var agentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

type agentWithKey struct {
	store.Agent
	APIKey string `json:"apiKey"`
}

func (a *api) createAgent(r *http.Request) (any, error) {
	in := struct {
		Name          string `json:"name"`
		RatePerMinute int    `json:"ratePerMinute"`
	}{RatePerMinute: defaultRate}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !agentName.MatchString(in.Name) {
		return nil, badRequest("name must be 1 to 64 letters, digits, dots, hyphens or underscores")
	}
	if in.RatePerMinute < 1 || in.RatePerMinute > maxRate {
		return nil, badRequest("ratePerMinute must be from 1 to %d", maxRate)
	}
	from(r).target = in.Name
	key, err := a.store.CreateAgent(r.Context(), in.Name, in.RatePerMinute)
	if err != nil {
		return nil, err
	}
	agent, err := a.store.Agent(r.Context(), in.Name)
	return agentWithKey{agent, key}, err
}

func (a *api) rotateKey(r *http.Request) (any, error) {
	agent, err := a.agent(r)
	if err != nil {
		return nil, err
	}
	key, err := a.store.RotateKey(r.Context(), agent.ID)
	return agentWithKey{agent, key}, err
}

func (a *api) deleteAgent(r *http.Request) (any, error) {
	agent, err := a.agent(r)
	if err != nil {
		return nil, err
	}
	if err := a.store.DeleteAgent(r.Context(), agent.ID); err != nil {
		return nil, err
	}
	a.pool.DropAgent(agent.ID)
	return nil, nil
}

func (a *api) setGrants(r *http.Request) (any, error) {
	var in struct {
		Tools *[]string `json:"tools"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Tools == nil {
		return nil, badRequest(`tools is required: ["*"] for all, [] for none`)
	}
	agent, err := a.agent(r)
	if err != nil {
		return nil, err
	}
	srv, err := a.server(r)
	if err != nil {
		return nil, err
	}
	known, err := a.store.Tools(r.Context(), srv.Slug, "")
	if err != nil {
		return nil, err
	}
	for _, name := range *in.Tools {
		if name != store.AllTools && !slices.ContainsFunc(known, func(t store.Tool) bool { return t.Name == name }) {
			return nil, badRequest("%s has no tool named %q", srv.Slug, name)
		}
	}
	if err := a.store.SetGrants(r.Context(), agent.ID, srv.ID, *in.Tools); err != nil {
		return nil, err
	}
	agent, err = a.agent(r)
	from(r).target = fmt.Sprintf("%s on %s: %s", agent.Name, srv.Slug, cmp.Or(strings.Join(*in.Tools, ", "), "none"))
	return agent, err
}

func (a *api) createAdmin(r *http.Request) (any, error) {
	var in struct {
		Name string     `json:"name"`
		Role store.Role `json:"role"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !agentName.MatchString(in.Name) || strings.EqualFold(in.Name, root) {
		return nil, badRequest("name must be 1 to 64 letters, digits, dots, hyphens or underscores, and not root")
	}
	if !in.Role.Valid() {
		return nil, badRequest("role must be viewer, approver or admin")
	}
	from(r).target = fmt.Sprintf("%s: %s", in.Name, in.Role)
	token, err := a.store.CreateAdmin(r.Context(), in.Name, in.Role)
	return map[string]any{"name": in.Name, "role": in.Role, "token": token}, err
}

func (a *api) deleteAdmin(r *http.Request) (any, error) {
	from(r).target = r.PathValue("admin")
	return nil, a.store.DeleteAdmin(r.Context(), r.PathValue("admin"))
}

func (a *api) changes(r *http.Request) (any, error) {
	before, limit, err := page(r)
	if err != nil {
		return nil, err
	}
	return a.store.Changes(r.Context(), before, limit)
}

// page reads the limit and before parameters of a log.
func page(r *http.Request) (before int64, limit int, err error) {
	limit = 100
	if s := r.FormValue("limit"); s != "" {
		if limit, err = strconv.Atoi(s); err != nil || limit < 1 || limit > 1000 {
			return 0, 0, badRequest("limit must be from 1 to 1000")
		}
	}
	if s := r.FormValue("before"); s != "" {
		if before, err = strconv.ParseInt(s, 10, 64); err != nil || before < 1 {
			return 0, 0, badRequest("before must be an id from the log")
		}
	}
	return before, limit, nil
}

func (a *api) calls(r *http.Request) (any, error) {
	before, limit, err := page(r)
	if err != nil {
		return nil, err
	}
	f := store.CallFilter{Agent: r.FormValue("agent"), Server: r.FormValue("server"), Status: r.FormValue("status"), Before: before, Limit: limit}
	return a.store.Calls(r.Context(), f)
}
