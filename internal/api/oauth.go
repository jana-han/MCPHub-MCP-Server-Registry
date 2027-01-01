package api

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/store"
	"github.com/jana-han/MCPHub-MCP-Server-Registry/internal/upstream"
)

const signInCookie = "mcphub_signin"

// startSignIn answers with the provider's page to send the admin to. The change
// is logged when they come back.
func (a *api) startSignIn(w http.ResponseWriter, r *http.Request) {
	page, err := func() (string, error) {
		who := from(r).admin
		if !who.Role.Includes(store.RoleAdmin) {
			return "", forbidden(store.RoleAdmin, who.Role)
		}
		// The provider returns the browser to publicURL, where it must be the one
		// that started, with its cookie.
		if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, origin(a.publicURL)) {
			return "", badRequest("open the dashboard at %s to sign in, or set MCPHUB_PUBLIC_URL to the address you use", a.publicURL)
		}
		var in struct {
			ClientID     string `json:"clientId"`
			ClientSecret string `json:"clientSecret"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if err := decode(r, &in); err != nil {
			return "", err
		}
		srv, err := a.server(r)
		if err != nil {
			return "", err
		}
		if srv.AuthHeader != "" {
			return "", badRequest("remove the stored credential first: a server uses either that or OAuth")
		}
		page, browser, err := a.pool.StartSignIn(r.Context(), srv, upstream.OAuthClient{ID: in.ClientID, Secret: in.ClientSecret}, a.publicURL+CallbackPath, who.Name)
		if err != nil {
			return "", &apiError{http.StatusBadGateway, fmt.Sprintf("could not start the sign-in: %v. If the provider does not let apps register themselves, "+
				"register one there with the redirect URL %s and enter its client ID", err, a.publicURL+CallbackPath)}
		}
		http.SetCookie(w, &http.Cookie{Name: signInCookie, Value: browser, Path: CallbackPath, MaxAge: 600,
			HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(a.publicURL, "https:")})
		return page, nil
	}()
	respond(w, r, map[string]string{"url": page}, err)
}

// finishSignIn is where the provider sends the browser back to. It carries no
// admin token: the state and the cookie show that an admin started this.
func (a *api) finishSignIn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer") // the address holds the code
	browser := ""
	if c, err := r.Cookie(signInCookie); err == nil {
		browser = c.Value
	}
	slug, admin, err := a.pool.FinishSignIn(r.Context(), browser, r.URL.Query())
	if err != nil {
		http.Error(w, fmt.Sprintf("Sign-in failed: %v.\n\nGo back to the dashboard and try again.", err), http.StatusBadRequest)
		return
	}
	if err := a.store.LogChange(r.Context(), admin, "sign in to server", slug); err != nil {
		slog.Error("log change", "admin", admin, "action", "sign in to server", "target", slug, "err", err)
	}
	if _, err := a.sync(r.Context(), slug); err != nil {
		slog.Error("sync after sign-in", "server", slug, "err", err)
	}
	http.SetCookie(w, &http.Cookie{Name: signInCookie, Path: CallbackPath, MaxAge: -1})
	http.Redirect(w, r, "/#servers", http.StatusSeeOther)
}

func (a *api) signOut(r *http.Request) (any, error) {
	srv, err := a.server(r)
	if err != nil {
		return nil, err
	}
	if err := a.store.DisconnectOAuth(r.Context(), srv.ID); err != nil {
		return nil, err
	}
	a.pool.DropServer(srv.ID)
	return nil, nil
}
