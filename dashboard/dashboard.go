// Package dashboard serves the web UI, a static page that uses the admin API.
package dashboard

import (
	"embed"
	"net/http"
)

//go:embed index.html app.js style.css
var files embed.FS

func Handler() http.Handler {
	h := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Tool descriptions come from third-party servers. The page only ever
		// inserts them as text; this policy backs that up.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}
