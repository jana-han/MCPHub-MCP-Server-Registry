package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
)

// provider is an MCP server behind a strict OAuth provider. It replaces refresh
// tokens on each use and revokes everything when an old one comes back.
type provider struct {
	*fake
	t        *testing.T
	url      string // of the MCP endpoint
	register bool   // lets clients register themselves

	mu              sync.Mutex
	lifetime        int // seconds an access token lasts
	n, refreshes    int
	access, refresh string // the only valid ones
	codes           map[string]url.Values
}

func newProvider(t *testing.T) *provider {
	p := &provider{fake: newFake(t), t: t, register: true, lifetime: 3600, codes: map[string]url.Values{}}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p.url = srv.URL + "/mcp"
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		ok := p.access != "" && r.Header.Get("Authorization") == "Bearer "+p.access
		p.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+srv.URL+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p.fake.mu.Lock()
		h := p.fake.handler
		p.fake.mu.Unlock()
		h.ServeHTTP(w, r)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, m{"resource": p.url, "authorization_servers": []string{srv.URL}, "scopes_supported": []string{"read"}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		meta := m{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}}
		if p.register {
			meta["registration_endpoint"] = srv.URL + "/register"
		}
		reply(w, meta)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var in m
		json.NewDecoder(r.Body).Decode(&in)
		in["client_id"] = "registered"
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(in)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		p.mu.Lock()
		defer p.mu.Unlock()
		ok := r.Form.Get("resource") == p.url
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			asked := p.codes[r.Form.Get("code")]
			delete(p.codes, r.Form.Get("code"))
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			ok = ok && asked != nil && asked.Get("code_challenge") == base64.RawURLEncoding.EncodeToString(sum[:]) &&
				asked.Get("redirect_uri") == r.Form.Get("redirect_uri") && asked.Get("resource") == p.url
		case "refresh_token":
			if r.Form.Get("refresh_token") != p.refresh {
				p.access, p.refresh = "", "" // replayed: revoke everything
				ok = false
			}
			p.refreshes++
		}
		if !ok || p.refresh == "revoked" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		p.n++
		p.access, p.refresh = fmt.Sprintf("access-token-%d", p.n), fmt.Sprintf("refresh-token-%d", p.n)
		reply(w, m{"access_token": p.access, "refresh_token": p.refresh, "token_type": "Bearer", "expires_in": p.lifetime})
	})
	return p
}

// approve is the person clicking Allow. It returns the callback's query.
func (p *provider) approve(page string) url.Values {
	u, err := url.Parse(page)
	if err != nil {
		p.t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	code := fmt.Sprintf("code-%d", len(p.codes))
	p.codes[code] = u.Query()
	return url.Values{"code": {code}, "state": {u.Query().Get("state")}}
}

func (h *hub) startSignIn(body any) (page string, cookie *http.Cookie) {
	h.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", h.url+"/api/servers/crm/oauth", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Origin", h.url)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct{ URL, Error string }
	json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != 200 || len(res.Cookies()) != 1 {
		h.t.Fatalf("start = %d %+v", res.StatusCode, out)
	}
	return out.URL, res.Cookies()[0]
}

func (h *hub) callback(answer url.Values, cookie *http.Cookie, want int) string {
	h.t.Helper()
	req, _ := http.NewRequest("GET", h.url+"/oauth/callback?"+answer.Encode(), nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		h.t.Fatalf("callback = %d %s, want %d", res.StatusCode, body, want)
	}
	return string(body)
}

func (h *hub) server() (srv store.Server) {
	h.t.Helper()
	h.do("GET", "/api/servers/crm", nil, &srv, 200)
	return srv
}

// signedIn is a hub signed in to p, with an agent that may call everything.
func signedIn(t *testing.T, p *provider) (*hub, *mcp.ClientSession) {
	t.Helper()
	h := newHub(t)
	var srv store.Server
	h.do("POST", "/api/servers", m{"slug": "crm", "url": p.url}, &srv, 200)
	if srv.Health != store.HealthUnhealthy {
		t.Fatal("the server answered without a sign-in")
	}
	page, cookie := h.startSignIn(m{})
	h.callback(p.approve(page), cookie, http.StatusSeeOther)
	if srv = h.server(); !srv.OAuth || srv.Health != store.HealthHealthy || srv.ToolCount != 2 {
		t.Fatalf("after sign-in: %+v", srv)
	}
	key := h.agent("a", 1000)
	h.grant("a", "crm", "*")
	return h, h.connect(key)
}

func TestOAuthSignIn(t *testing.T) {
	p := newProvider(t)
	h, s := signedIn(t, p)
	if text, isErr := call(t, s, "crm__read"); isErr || text != "ran read" {
		t.Fatalf("call = %q, %v", text, isErr)
	}
	var log []store.Change
	h.do("GET", "/api/changes", nil, &log, 200)
	if log[2].Action != "sign in to server" || log[2].Admin != "root" || log[2].Target != "crm" {
		t.Fatalf("log = %+v", log)
	}
	if body := h.do("GET", "/api/servers", nil, nil, 200); strings.Contains(body, "-token-") {
		t.Fatalf("token shown: %s", body)
	}
	for _, suffix := range []string{"", "-wal"} {
		if raw, _ := os.ReadFile(h.dbPath + suffix); bytes.Contains(raw, []byte("-token-")) {
			t.Fatal("a token is in the database in the clear")
		}
	}
	h.do("DELETE", "/api/servers/crm/oauth", nil, nil, 204)
	if text, isErr := call(t, s, "crm__read"); !isErr || !strings.Contains(text, "did not run") {
		t.Fatalf("after signing out = %q", text)
	}
}

func TestOnlyTheBrowserThatStartedCanFinish(t *testing.T) {
	h, p := newHub(t), newProvider(t)
	h.do("POST", "/api/servers", m{"slug": "crm", "url": p.url}, nil, 200)
	page, cookie := h.startSignIn(m{})
	answer := p.approve(page)
	h.callback(answer, nil, 400)
	h.callback(answer, &http.Cookie{Name: cookie.Name, Value: "guess"}, 400)
	h.callback(url.Values{"code": {"x"}, "state": {"guess"}}, cookie, 400)
	h.callback(answer, cookie, http.StatusSeeOther) // the attempts above did no harm
	h.callback(answer, cookie, 400)                 // once only

	page, cookie = h.startSignIn(m{})
	answer = p.approve(page)
	answer.Del("code")
	answer.Set("error", "access_denied")
	if body := h.callback(answer, cookie, 400); !strings.Contains(body, "access_denied") {
		t.Fatalf("refusal = %q", body)
	}
	if !h.server().OAuth {
		t.Fatal("a failed second sign-in lost the first")
	}

	req, _ := http.NewRequest("POST", h.url+"/api/servers/crm/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Origin", "http://other.example")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("start from another address = %d", res.StatusCode)
	}
}

func TestExpiredTokenIsRefreshedOnce(t *testing.T) {
	p := newProvider(t)
	p.lifetime = 1 // already counts as expired: less than the library's margin
	h, s := signedIn(t, p)
	p.mu.Lock()
	p.lifetime, p.refreshes = 3600, 0
	p.mu.Unlock()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "crm__read"})
			if err != nil || res.IsError {
				t.Errorf("call = %+v, %v", res, err)
			}
		})
	}
	wg.Wait()
	if p.refreshes != 1 {
		t.Fatalf("refreshed %d times for one expiry", p.refreshes)
	}
	// The session, and whatever the server keeps in it, outlives the token.
	n := 0
	p.sessions.Range(func(any, any) bool { n++; return true })
	if n != 1 {
		t.Fatalf("%d upstream sessions, want 1", n)
	}

	// The provider stops accepting a token before it said it would.
	p.mu.Lock()
	p.access = "other"
	p.mu.Unlock()
	call(t, s, "crm__read")
	if text, isErr := call(t, s, "crm__read"); isErr {
		t.Fatalf("not recovered: %q", text)
	}

	// The person revokes access altogether.
	h.do("PATCH", "/api/servers/crm/tools/write", m{"requiresApproval": true}, nil, 204)
	mustWait(t, s, `{}`)
	h.decide(h.approvals()[0].ID, "approve", 204)
	p.mu.Lock()
	p.access, p.refresh = "", "revoked"
	p.mu.Unlock()
	h.do("POST", "/api/servers/crm/sync", nil, nil, 200)
	runs := p.runs.Load()
	if text, _ := callWith(t, s, "crm__write", `{}`); !strings.Contains(text, "did not run") || p.runs.Load() != runs {
		t.Fatalf("call = %q", text)
	}
	if got := h.approvals()[0].Status; got != "approved" {
		t.Fatalf("the unused approval is %s", got)
	}
	h.do("POST", "/api/servers/crm/sync", nil, nil, 200)
	if got := h.server().LastError; !strings.Contains(got, "sign in again") {
		t.Fatalf("lastError = %q", got)
	}
}

func TestOAuthEndsWhenTheServerMoves(t *testing.T) {
	p, other := newProvider(t), newFake(t)
	h, _ := signedIn(t, p)
	h.do("PATCH", "/api/servers/crm", m{"description": "x"}, nil, 200)
	if !h.server().OAuth {
		t.Fatal("editing the description signed the hub out")
	}
	page, cookie := h.startSignIn(m{})
	h.do("PATCH", "/api/servers/crm", m{"url": other.url}, nil, 200)
	if h.server().OAuth {
		t.Fatal("still signed in after moving")
	}
	// A sign-in begun for the old address must not apply to the new one.
	h.callback(p.approve(page), cookie, 400)
	h.do("PATCH", "/api/servers/crm", m{"url": p.url, "auth": m{"header": "X-Api-Key", "value": "k"}}, nil, 200)
	h.do("POST", "/api/servers/crm/oauth", m{}, nil, 400)
}

func TestOAuthWithAClientRegisteredByHand(t *testing.T) {
	h, p := newHub(t), newProvider(t)
	p.register = false
	h.do("POST", "/api/servers", m{"slug": "crm", "url": p.url}, nil, 200)
	if body := h.do("POST", "/api/servers/crm/oauth", m{}, nil, 502); !strings.Contains(body, h.url+"/oauth/callback") {
		t.Fatalf("the error does not say what to register: %s", body)
	}
	page, cookie := h.startSignIn(m{"clientId": "mine", "clientSecret": "shh"})
	if !strings.Contains(page, "client_id=mine") {
		t.Fatalf("page = %s", page)
	}
	h.callback(p.approve(page), cookie, http.StatusSeeOther)
	if srv := h.server(); srv.Health != store.HealthHealthy {
		t.Fatalf("server = %+v", srv)
	}
}
