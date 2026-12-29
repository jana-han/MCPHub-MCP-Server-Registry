// Command demo-server is a small MCP server to try MCPHub with. It has made-up
// customers and refunds nothing.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type lookupIn struct {
	Email string `json:"email" jsonschema:"the customer's email address"`
}

type refundIn struct {
	OrderID string  `json:"orderId" jsonschema:"the order to refund"`
	Amount  float64 `json:"amount" jsonschema:"amount in pounds"`
}

func text(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}}}
}

func main() {
	s := mcp.NewServer(&mcp.Implementation{Name: "demo", Version: "1.0.0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "lookup_customer", Description: "Find a customer by email"},
		func(_ context.Context, _ *mcp.CallToolRequest, in lookupIn) (*mcp.CallToolResult, any, error) {
			if in.Email != "ada@example.com" {
				return nil, nil, fmt.Errorf("no customer with email %s", in.Email)
			}
			return text("Ada Example, order A-100, £20.00"), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "refund_order", Description: "Refund an order"},
		func(_ context.Context, _ *mcp.CallToolRequest, in refundIn) (*mcp.CallToolResult, any, error) {
			return text("Refunded £%.2f on %s", in.Amount, in.OrderID), nil, nil
		})

	// Set DEMO_TOKEN to require it as a bearer token, and see MCPHub supply it.
	h := http.Handler(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{DisableLocalhostProtection: true}))
	if token := os.Getenv("DEMO_TOKEN"); token != "" {
		next := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	http.Handle("/mcp", h)
	addr := os.Getenv("DEMO_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9000"
	}
	log.Printf("demo MCP server on %s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
