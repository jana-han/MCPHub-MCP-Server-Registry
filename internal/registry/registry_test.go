package registry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The shape of real answers from registry.modelcontextprotocol.io.
const answer = `{"servers":[
 {"server":{"name":"app.linear/linear","title":"Linear","description":"Issues","version":"1.0.0","websiteUrl":"javascript:alert(1)",
   "repository":{"url":"https://github.com/linear/linear","source":"github"},
   "remotes":[{"type":"streamable-http","url":"https://mcp.linear.app/mcp"},{"type":"sse","url":"https://mcp.linear.app/sse"}]},
  "_meta":{"io.modelcontextprotocol.registry/official":{"status":"active","isLatest":true}}},
 {"server":{"name":"ai.example/keyed","description":"Needs a key","version":"2","remotes":[{"type":"streamable-http","url":"https://{tenant}.example.ai/mcp",
   "headers":[{"name":"Authorization","description":"Bearer token","isRequired":true,"isSecret":true,"value":"Bearer {key}"}]}]}},
 {"server":{"name":"io.example/old","description":"","version":"1","remotes":[{"type":"streamable-http","url":"https://old.example/mcp"}]},
  "_meta":{"io.modelcontextprotocol.registry/official":{"status":"deprecated"}}},
 {"server":{"name":"io.example/local","description":"","version":"1","packages":[{"registryType":"npm","identifier":"x"}]}}
],"metadata":{"nextCursor":"a/b:1","count":4}}`

func TestSearch(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Path + "?" + r.URL.RawQuery
		w.Write([]byte(answer))
	}))
	defer srv.Close()
	page, err := New(srv.URL+"/").Search(context.Background(), "a&b", "x/y:1")
	if err != nil {
		t.Fatal(err)
	}
	if want := "/v0.1/servers?cursor=x%2Fy%3A1&limit=100&search=a%26b&version=latest"; query != want {
		t.Errorf("asked %s, want %s", query, want)
	}
	got, _ := json.Marshal(page)
	want := `{"servers":[{"name":"app.linear/linear","title":"Linear","description":"Issues","version":"1.0.0","repository":"https://github.com/linear/linear","url":"https://mcp.linear.app/mcp"},` +
		`{"name":"ai.example/keyed","description":"Needs a key","version":"2","url":"https://{tenant}.example.ai/mcp","headers":[{"name":"Authorization","description":"Bearer token","required":true}]}],"next":"a/b:1"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestSearchReportsABrokenRegistry(t *testing.T) {
	for _, h := range []http.HandlerFunc{
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) },
	} {
		srv := httptest.NewServer(h)
		if _, err := New(srv.URL).Search(context.Background(), "", ""); err == nil {
			t.Error("no error")
		}
		srv.Close()
	}
}
