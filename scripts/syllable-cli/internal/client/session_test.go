package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func pendingSession(w http.ResponseWriter, id string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "2")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": "SESSION_NOT_YET_AVAILABLE", "session_id": id})
}

func TestGetSessionPendingThenReady(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/sessions/101" || r.Header.Get("Syllable-API-Key") != "synthetic-key" {
			t.Errorf("wrong scoped request: %s", r.URL.Path)
		}
		if calls.Add(1) == 1 {
			pendingSession(w, "101")
			return
		}
		_, _ = w.Write([]byte(`{"session_id":"101","timestamp":"2026-12-02T00:00:00Z"}`))
	}))
	defer server.Close()
	start := time.Now()
	data, status, err := New(server.URL, "synthetic-key").GetSession(context.Background(), "101", 10*time.Second)
	if err != nil || status != 200 || !strings.Contains(string(data), "timestamp") || calls.Load() != 2 {
		t.Fatalf("status=%d err=%v calls=%d body=%s", status, err, calls.Load(), data)
	}
	if time.Since(start) < 2*time.Second {
		t.Fatal("ignored Retry-After")
	}
}

func TestGetSessionBudgetAndZeroWaitPreservePending(t *testing.T) {
	for _, budget := range []time.Duration{0, 10 * time.Millisecond} {
		t.Run(budget.String(), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				pendingSession(w, "101")
			}))
			defer server.Close()
			data, status, err := New(server.URL, "synthetic-key").GetSession(context.Background(), "101", budget)
			if err != nil || status != 202 || !strings.Contains(string(data), "SESSION_NOT_YET_AVAILABLE") || calls.Load() != 1 {
				t.Fatalf("status=%d err=%v calls=%d", status, err, calls.Load())
			}
		})
	}
}

func TestGetSessionStopsOnTerminalResponses(t *testing.T) {
	for _, status := range []int{403, 404, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"detail":"Read failed"}`))
			}))
			defer server.Close()
			_, got, err := New(server.URL, "synthetic-key").GetSession(context.Background(), "101", time.Minute)
			if err == nil || got != status || calls.Load() != 1 {
				t.Fatalf("status=%d err=%v calls=%d", got, err, calls.Load())
			}
		})
	}
}

func TestGetSessionRejectsUnrelatedAcceptedResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { pendingSession(w, "202") }))
	defer server.Close()
	_, _, err := New(server.URL, "synthetic-key").GetSession(context.Background(), "101", time.Minute)
	if err == nil || !strings.Contains(err.Error(), "invalid pending") {
		t.Fatalf("expected protocol error, got %v", err)
	}
}

func TestGetSessionCancellationStopsPolling(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pendingSession(w, "101")
		cancel()
	}))
	defer server.Close()
	_, _, err := New(server.URL, "synthetic-key").GetSession(ctx, "101", time.Minute)
	if err == nil {
		t.Fatal("expected cancellation")
	}
}

func TestSessionPendingDelayHonorsServerMinimum(t *testing.T) {
	for attempt := 0; attempt < 8; attempt++ {
		if delay := sessionPendingDelay(attempt, http.Header{"Retry-After": []string{"90"}}, time.Now()); delay < 90*time.Second {
			t.Fatalf("attempt %d shortened server delay to %s", attempt, delay)
		}
	}
}

func TestGenericGetDoesNotPollOther202Responses(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(202) }))
	defer server.Close()
	_, status, err := New(server.URL, "synthetic-key").Get("/api/v1/other")
	if err != nil || status != 202 || calls.Load() != 1 {
		t.Fatalf("status=%d err=%v calls=%d", status, err, calls.Load())
	}
}
