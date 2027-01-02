package upstream

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
)

const (
	signInTimeout = 10 * time.Minute // for the admin, at the provider
	oauthTimeout  = 30 * time.Second // for the provider to answer the hub
)

// grant is everything needed to keep using one sign-in.
type grant struct {
	ClientID     string
	ClientSecret string
	AuthStyle    oauth2.AuthStyle
	TokenURL     string
	Resource     string
	Token        *oauth2.Token
}

// signIn is one that has been started and is waiting for the admin to return.
type signIn struct {
	srv     store.Server
	admin   string
	browser string // secret known to the browser that started it
	result  chan *auth.AuthorizationResult
	done    chan error
	cancel  context.CancelFunc
}

type oauthState struct {
	mu      sync.Mutex
	pending map[string]*signIn // by OAuth state
	refresh sync.Map           // server ID to *sync.Mutex
}

// OAuthClient is an app an admin registered with the provider by hand. It is
// empty for providers that let the hub register itself.
type OAuthClient struct{ ID, Secret string }

// StartSignIn finds the server's OAuth provider and returns the page where the
// admin signs in. browser must be presented again to FinishSignIn, so that
// nobody can be tricked into finishing a sign-in that someone else started.
func (p *Pool) StartSignIn(ctx context.Context, srv store.Server, client OAuthClient, redirectURL, admin string) (page, browser string, err error) {
	if u, err := url.Parse(srv.URL); err != nil || (u.Scheme != "https" && !loopback(u.Hostname())) {
		return "", "", errors.New("OAuth needs a server with an https url")
	}
	ctx, cancelStart := context.WithTimeout(ctx, oauthTimeout)
	defer cancelStart()
	flow, cancel := context.WithTimeout(context.Background(), signInTimeout)
	s := &signIn{srv: srv, admin: admin, browser: rand.Text(), cancel: cancel,
		result: make(chan *auth.AuthorizationResult, 1), done: make(chan error, 1)}

	pages := make(chan string, 1)
	var resource string
	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL:           redirectURL,
		RequestRefreshToken:   true,
		AcceptUnadvertisedIss: true,
		// No transport, so that the SDK adds its guard against a server sending
		// the hub to private addresses.
		Client: &http.Client{Timeout: oauthTimeout},
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			u, err := url.Parse(args.URL)
			if err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname()))) {
				return nil, errors.New("the provider's sign-in page is not an https address")
			}
			resource = u.Query().Get("resource")
			state := u.Query().Get("state")
			p.addSignIn(state, s)
			defer p.removeSignIn(state)
			pages <- args.URL
			select {
			case r := <-s.result:
				r.State = state
				return r, nil
			case <-ctx.Done():
				return nil, errors.New("the sign-in was not finished in time, or was started again")
			}
		},
		NewTokenSource: func(ctx context.Context, c *oauth2.Config, t *oauth2.Token) (oauth2.TokenSource, error) {
			data, err := json.Marshal(grant{c.ClientID, c.ClientSecret, c.Endpoint.AuthStyle, c.Endpoint.TokenURL, resource, t})
			if err != nil {
				return nil, err
			}
			return oauth2.StaticTokenSource(t), p.store.ConnectOAuth(ctx, srv, data)
		},
	}
	if client.ID != "" {
		cfg.PreregisteredClient = &oauthex.ClientCredentials{ClientID: client.ID}
		if client.Secret != "" {
			cfg.PreregisteredClient.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: client.Secret}
		}
	} else {
		cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName:              "MCPHub",
			RedirectURIs:            []string{redirectURL},
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			TokenEndpointAuthMethod: "none", // PKCE protects the exchange
		}}
	}
	h, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		cancel()
		return "", "", err
	}
	req, res, err := p.challenge(ctx, srv.URL)
	if err != nil {
		cancel()
		return "", "", err
	}
	go func() {
		defer cancel()
		s.done <- h.Authorize(flow, req, res)
	}()
	select {
	case page := <-pages:
		return page, s.browser, nil
	case err := <-s.done:
		return "", "", err
	case <-ctx.Done():
		cancel()
		return "", "", errors.New("the provider did not answer in time")
	}
}

// challenge asks the server, without a credential, how to sign in.
func (p *Pool) challenge(ctx context.Context, endpoint string) (*http.Request, *http.Response, error) {
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"mcphub","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := p.base.RoundTrip(req)
	if err != nil {
		return nil, nil, err
	}
	res.Body.Close()
	// Some servers only ask for a sign-in later, and then say less. The SDK
	// looks in the standard places either way.
	return req, &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody,
		Header: http.Header{"Www-Authenticate": res.Header["Www-Authenticate"]}}, nil
}

func (p *Pool) addSignIn(state string, s *signIn) {
	p.oauth.mu.Lock()
	defer p.oauth.mu.Unlock()
	for _, other := range p.oauth.pending {
		if other.srv.ID == s.srv.ID {
			other.cancel() // the admin started again
		}
	}
	p.oauth.pending[state] = s
}

func (p *Pool) removeSignIn(state string) {
	p.oauth.mu.Lock()
	defer p.oauth.mu.Unlock()
	delete(p.oauth.pending, state)
}

// FinishSignIn completes a sign-in with what the provider put in the redirect,
// and returns the server and the admin who started it.
func (p *Pool) FinishSignIn(ctx context.Context, browser string, answer url.Values) (slug, admin string, err error) {
	state := answer.Get("state")
	p.oauth.mu.Lock()
	s := p.oauth.pending[state]
	if s == nil || s.browser != browser {
		p.oauth.mu.Unlock()
		return "", "", errors.New("this sign-in has expired, or was started in another browser")
	}
	delete(p.oauth.pending, state)
	p.oauth.mu.Unlock()

	if code := answer.Get("code"); code == "" {
		s.cancel()
		return "", "", fmt.Errorf("the provider refused: %s %s", answer.Get("error"), answer.Get("error_description"))
	}
	s.result <- &auth.AuthorizationResult{Code: answer.Get("code"), Iss: answer.Get("iss")}
	select {
	case err := <-s.done:
		return s.srv.Slug, s.admin, err
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

// accessToken returns a token for srv, refreshing it first if it has expired.
func (p *Pool) accessToken(ctx context.Context, srv store.Server) (string, error) {
	return p.withGrant(ctx, srv, func(g *grant) (changed bool, err error) {
		if g.Token.Valid() {
			return false, nil
		}
		if g.Token.RefreshToken == "" {
			return false, errors.New("the OAuth sign-in has expired: sign in again")
		}
		return true, g.refresh(ctx)
	})
}

// rejected notes that the server refused a token before its stated expiry, so
// that the next use refreshes it.
func (p *Pool) rejected(ctx context.Context, srv store.Server, token string) {
	_, err := p.withGrant(ctx, srv, func(g *grant) (bool, error) {
		if g.Token.AccessToken != token || g.Token.RefreshToken == "" {
			return false, nil
		}
		g.Token.Expiry = time.Unix(1, 0)
		return true, nil
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Error("expire OAuth token", "server", srv.Slug, "err", err)
	}
}

// withGrant lets one caller at a time use a server's grant. Providers replace
// the refresh token each time it is used, and may revoke everything if an old
// one is used again.
func (p *Pool) withGrant(ctx context.Context, srv store.Server, fn func(*grant) (changed bool, err error)) (string, error) {
	l, _ := p.oauth.refresh.LoadOrStore(srv.ID, new(sync.Mutex))
	lock := l.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	data, err := p.store.OAuthGrant(ctx, srv)
	if err != nil {
		return "", fmt.Errorf("OAuth sign-in: %w", err)
	}
	var g grant
	if err := json.Unmarshal(data, &g); err != nil {
		return "", err
	}
	changed, err := fn(&g)
	if err != nil || !changed {
		return g.Token.AccessToken, err
	}
	if data, err = json.Marshal(g); err != nil {
		return "", err
	}
	return g.Token.AccessToken, p.store.SaveOAuthGrant(context.WithoutCancel(ctx), srv, data)
}

func (g *grant) refresh(ctx context.Context) error {
	// An agent hanging up must not lose the new refresh token halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oauthTimeout)
	defer cancel()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
	cfg := oauth2.Config{ClientID: g.ClientID, ClientSecret: g.ClientSecret,
		Endpoint: oauth2.Endpoint{TokenURL: g.TokenURL, AuthStyle: g.AuthStyle}}
	// Exchange rather than TokenSource, which cannot send the resource that the
	// MCP specification requires in every token request.
	t, err := cfg.Exchange(ctx, "",
		oauth2.SetAuthURLParam("grant_type", "refresh_token"),
		oauth2.SetAuthURLParam("refresh_token", g.Token.RefreshToken),
		oauth2.SetAuthURLParam("resource", g.Resource))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.ErrorCode == "invalid_grant" {
			return errors.New("the OAuth sign-in was revoked or has expired: sign in again")
		}
		return fmt.Errorf("refresh the OAuth token: %w", err)
	}
	if t.RefreshToken == "" {
		t.RefreshToken = g.Token.RefreshToken
	}
	g.Token = t
	return nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}
