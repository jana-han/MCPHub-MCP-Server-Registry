package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func start(t *testing.T, h http.HandlerFunc) *Notifier {
	srv := httptest.NewServer(h)
	n := New(srv.URL+"/secret-path", "http://hub")
	n.retryAfter = []time.Duration{time.Millisecond, time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); n.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; srv.Close() })
	return n
}

func TestRetriesUntilDelivered(t *testing.T) {
	var tries atomic.Int32
	got := make(chan Message, 1)
	n := start(t, func(w http.ResponseWriter, r *http.Request) {
		if tries.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var m Message
		json.NewDecoder(r.Body).Decode(&m)
		got <- m
	})
	n.Send(Message{Event: ApprovalRequested, Text: "Look.", Server: "crm", ApprovalID: 7})
	m := <-got
	if m.ApprovalID != 7 || m.URL != "http://hub/#approvals" || m.Text != "Look. http://hub/#approvals" {
		t.Fatalf("message = %+v", m)
	}
}

func TestGivesUpWithoutLoggingTheURL(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(old)

	var tries atomic.Int32
	n := New("http://127.0.0.1:1/secret-path", "http://hub")
	n.retryAfter = nil
	if err := n.deliver(context.Background(), Message{}); err == nil || strings.Contains(err.Error(), "secret-path") {
		t.Fatalf("err = %v", err)
	}
	rejecting := start(t, func(w http.ResponseWriter, _ *http.Request) { tries.Add(1); w.WriteHeader(http.StatusNotFound) })
	if err := rejecting.deliver(context.Background(), Message{}); err == nil || tries.Load() != 1 {
		t.Fatalf("err = %v after %d tries, want one", err, tries.Load())
	}
	if strings.Contains(out.String(), "secret-path") {
		t.Fatal("the webhook URL was logged")
	}
}

func TestSendNeverBlocks(t *testing.T) {
	n := New("http://127.0.0.1:1/", "http://hub") // nothing reads the queue
	for range 200 {
		n.Send(Message{Event: ServerUnhealthy})
	}
	New("", "").Send(Message{}) // off
}
