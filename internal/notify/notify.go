// Package notify tells people, through a webhook, that something needs them.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// Events.
const (
	ApprovalRequested = "approval.requested"
	ToolsToReview     = "tools.to_review"
	ServerUnhealthy   = "server.unhealthy"
)

// Message is the webhook's body. Slack and compatible services show Text.
type Message struct {
	Event  string `json:"event"`
	Text   string `json:"text"`
	URL    string `json:"url"` // the dashboard page to go to
	Server string `json:"server"`
	Tool   string `json:"tool,omitempty"`
	Agent  string `json:"agent,omitempty"`
	// ApprovalID is the request to decide on. Its arguments are left out: they
	// may be private, and this goes to another service.
	ApprovalID int64 `json:"approvalId,omitempty"`
}

var pages = map[string]string{ApprovalRequested: "approvals", ToolsToReview: "tools", ServerUnhealthy: "servers"}

// Notifier sends messages in the background. A nil Notifier sends nothing.
type Notifier struct {
	webhook, publicURL string
	queue              chan Message
	client             *http.Client
	retryAfter         []time.Duration
}

// New returns nil when webhook is empty. publicURL is where people open the hub.
func New(webhook, publicURL string) *Notifier {
	if webhook == "" {
		return nil
	}
	return &Notifier{
		webhook: webhook, publicURL: publicURL,
		queue: make(chan Message, 100),
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		retryAfter: []time.Duration{time.Second, 10 * time.Second},
	}
}

// Send queues a message and never blocks: an agent's call must not wait for a
// chat service.
func (n *Notifier) Send(m Message) {
	if n == nil {
		return
	}
	m.URL = n.publicURL + "/#" + pages[m.Event]
	m.Text += " " + m.URL
	select {
	case n.queue <- m:
	default:
		slog.Error("notification dropped: the webhook is too slow", "event", m.Event, "server", m.Server)
	}
}

// Run delivers messages until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	if n == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-n.queue:
			if err := n.deliver(ctx, m); err != nil {
				slog.Error("notification not delivered", "event", m.Event, "server", m.Server, "err", err)
			}
		}
	}
}

func (n *Notifier) deliver(ctx context.Context, m Message) error {
	for attempt := 0; ; attempt++ {
		retry, err := n.post(ctx, m)
		if err == nil || !retry || attempt == len(n.retryAfter) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(n.retryAfter[attempt]):
		}
	}
}

func (n *Notifier) post(ctx context.Context, m Message) (retry bool, err error) {
	body, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.webhook, bytes.NewReader(body))
	if err != nil {
		return false, errors.New("the webhook URL is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := n.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is itself a secret, so it must not be logged
		}
		return true, err
	}
	res.Body.Close()
	if res.StatusCode/100 == 2 {
		return false, nil
	}
	return res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests, fmt.Errorf("the webhook answered %s", res.Status)
}
