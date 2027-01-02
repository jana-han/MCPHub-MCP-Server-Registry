// Package registry searches a public MCP registry, so that an admin can pick a
// server to register. It follows the registry API, version 0.1.
package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Default is the official registry.
const Default = "https://registry.modelcontextprotocol.io"

const maxBody = 8 << 20

// Listing is one way to reach a server in the registry. Everything in it was
// written by whoever published the server.
type Listing struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Website     string `json:"website,omitempty"`
	Repository  string `json:"repository,omitempty"`
	// URL may have {placeholders} to fill in.
	URL string `json:"url"`
	// Headers the server asks for, such as an API key.
	Headers []Header `json:"headers,omitempty"`
}

type Header struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
}

type Page struct {
	Servers []Listing `json:"servers"`
	// Next is the cursor for the next page, or "" on the last one.
	Next string `json:"next,omitempty"`
}

type Client struct {
	base string
	http *http.Client
}

func New(base string) *Client {
	return &Client{strings.TrimRight(base, "/"), &http.Client{Timeout: 15 * time.Second}}
}

// Search lists servers whose name contains q, leaving out those the hub cannot
// use: it connects over streamable HTTP only. A page can therefore be empty and
// still have a next one.
func (c *Client) Search(ctx context.Context, q, cursor string) (Page, error) {
	params := url.Values{"version": {"latest"}, "limit": {"100"}}
	if q != "" {
		params.Set("search", q)
	}
	if cursor != "" {
		params.Set("cursor", cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v0.1/servers?"+params.Encode(), nil)
	if err != nil {
		return Page{}, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return Page{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Page{}, fmt.Errorf("the registry answered %s", res.Status)
	}
	var body struct {
		Servers []struct {
			Server struct {
				Name, Title, Description, Version, WebsiteURL string
				Repository                                    struct{ URL string }
				Remotes                                       []struct {
					Type, URL string
					Headers   []struct {
						Name, Description string
						IsRequired        bool
					}
				}
			}
			Meta map[string]struct{ Status string } `json:"_meta"`
		}
		Metadata struct{ NextCursor string }
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, maxBody)).Decode(&body); err != nil {
		return Page{}, fmt.Errorf("the registry's answer could not be read: %w", err)
	}
	page := Page{Servers: []Listing{}, Next: body.Metadata.NextCursor}
	for _, e := range body.Servers {
		if s := e.Meta["io.modelcontextprotocol.registry/official"].Status; s != "" && s != "active" {
			continue // deprecated or deleted
		}
		for _, r := range e.Server.Remotes {
			if r.Type != "streamable-http" {
				continue
			}
			l := Listing{Name: e.Server.Name, Title: e.Server.Title, Description: e.Server.Description,
				Version: e.Server.Version, Website: web(e.Server.WebsiteURL), Repository: web(e.Server.Repository.URL), URL: r.URL}
			for _, h := range r.Headers {
				l.Headers = append(l.Headers, Header{h.Name, h.Description, h.IsRequired})
			}
			page.Servers = append(page.Servers, l)
		}
	}
	return page, nil
}

// web keeps only links that are safe to click.
func web(raw string) string {
	if u, err := url.Parse(raw); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return raw
}
