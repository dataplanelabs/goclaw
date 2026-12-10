package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A gateway that answers 502 with an HTML page, in front of a healthy fallback provider,
// through the real OpenAI-compatible client and the real fallback wrapper.
func TestFallbackE2E_HTML502ThenFallbackAnswers(t *testing.T) {
	var primaryHits, backupHits atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(htmlGateway502))
	}))
	defer primarySrv.Close()
	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"answer from the fallback"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`))
	}))
	defer backupSrv.Close()

	primary := NewOpenAIProvider("primary-llm", "test-key", primarySrv.URL, "model-a")
	primary.retryConfig = RetryConfig{Attempts: 3, MinDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond}
	backup := NewOpenAIProvider("backup-llm", "test-key", backupSrv.URL, "model-b")

	clock := &fakeClock{}
	p := NewModelFallbackProvider(
		FallbackCandidate{ProviderName: "primary-llm", Model: "model-a", Provider: primary},
		[]FallbackCandidate{{ProviderName: "backup-llm", Model: "model-b", Provider: backup}},
		0, true,
	).WithServerErrorBackoff(ServerErrorBackoff{Retries: 1, Base: 10 * time.Second})
	p.sleep = clock.sleep

	resp, err := p.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "answer from the fallback" {
		t.Fatalf("content = %q", resp.Content)
	}
	if got := primaryHits.Load(); got != 6 {
		t.Errorf("primary hits = %d, want 6 (3 client attempts x 2 rounds)", got)
	}
	if got := backupHits.Load(); got != 1 {
		t.Errorf("backup hits = %d, want 1", got)
	}
	if len(clock.sleeps) != 1 || clock.sleeps[0] != 10*time.Second {
		t.Errorf("backoff sleeps = %v, want [10s]", clock.sleeps)
	}
}

// A 4xx from the primary is not a server error: no backoff, same fallback behaviour as before.
func TestFallbackE2E_400IsNotRetriedAsServerError(t *testing.T) {
	var primaryHits atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad request"}`))
	}))
	defer primarySrv.Close()
	backup := &scriptedProvider{name: "backup", model: "m2"}

	primary := NewOpenAIProvider("primary-llm", "test-key", primarySrv.URL, "model-a")
	clock := &fakeClock{}
	p := NewModelFallbackProvider(
		FallbackCandidate{ProviderName: "primary-llm", Model: "model-a", Provider: primary},
		[]FallbackCandidate{{ProviderName: "backup", Model: "m2", Provider: backup}},
		0, false,
	)
	p.sleep = clock.sleep

	if _, err := p.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}); err == nil {
		t.Fatal("a plain 400 must still be returned, not hidden by a fallback")
	}
	if primaryHits.Load() != 1 || backup.calls != 0 || len(clock.sleeps) != 0 {
		t.Fatalf("primary=%d backup=%d sleeps=%v, want 1, 0, none", primaryHits.Load(), backup.calls, clock.sleeps)
	}
}
