package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func blockedRouter(t *testing.T, strategy string, reasons ...string) *ChatGPTOAuthRouter {
	t.Helper()
	tenantID := uuid.New()
	registry := NewRegistry(nil)
	names := make([]string, 0, len(reasons))
	for i, reason := range reasons {
		name := fmt.Sprintf("acct-%d", i)
		names = append(names, name)
		registry.RegisterForTenant(tenantID, NewCodexProvider(name, &routeEligibilityTokenSource{
			token:       "token",
			eligibility: RouteEligibility{Class: RouteEligibilityBlocked, Reason: reason},
		}, "http://127.0.0.1", "gpt-5.4"))
	}
	return NewChatGPTOAuthRouter(tenantID, registry, names[0], strategy, names[1:])
}

func codexFailedServer(t *testing.T, events ...codexSSEEvent) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range events {
			fmt.Fprintf(w, "data: %s\n\n", mustJSON(ev))
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func responseFailed(code, message string) codexSSEEvent {
	return codexSSEEvent{Type: "response.failed", Response: &codexAPIResponse{
		Status: "failed",
		Error:  &codexErrorDetail{Code: code, Message: message},
	}}
}

func textDelta(text string) codexSSEEvent {
	return codexSSEEvent{Type: "response.output_text.delta", ItemID: "msg-1", Delta: text}
}

func fallbackOver(primary Provider) (*ModelFallbackProvider, *testFallbackProvider) {
	backup := &testFallbackProvider{name: "backup", model: "backup-model"}
	return NewModelFallbackProvider(FallbackCandidate{
		ProviderName: "codex-pool",
		Provider:     primary,
		Model:        "gpt-5.4",
	}, []FallbackCandidate{
		{ProviderName: "backup", Provider: backup, Model: "backup-model"},
	}, 0, true), backup
}

func codexOn(srv *httptest.Server) *CodexProvider {
	p := NewCodexProvider("acct-a", &staticTokenSource{token: "token"}, srv.URL, "gpt-5.4")
	p.retryConfig.Attempts = 1
	return p
}

func TestModelFallbackTakesOverWhenCodexRouterHasNoEligibleAccount(t *testing.T) {
	for _, strategy := range []string{"priority_order", "round_robin"} {
		for _, reasons := range [][]string{
			{"exhausted", "exhausted"},
			{"exhausted", "reauth"},
			{"billing", "billing"},
			{"needs_setup", "forbidden"},
			{"disabled"},
		} {
			t.Run(fmt.Sprintf("%s/%v", strategy, reasons), func(t *testing.T) {
				fb, backup := fallbackOver(blockedRouter(t, strategy, reasons...))

				resp, err := fb.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
				if err != nil {
					t.Fatalf("Chat() error = %v, want the fallback candidate to answer", err)
				}
				if resp.Content != "backup-model" || backup.calls != 1 {
					t.Fatalf("Chat() = %q, backup calls = %d, want backup-model / 1", resp.Content, backup.calls)
				}

				fb, backup = fallbackOver(blockedRouter(t, strategy, reasons...))
				resp, err = fb.ChatStream(context.Background(), ChatRequest{}, func(StreamChunk) {})
				if err != nil {
					t.Fatalf("ChatStream() error = %v, want the fallback candidate to answer", err)
				}
				if resp.Content != "backup-model" || backup.calls != 1 {
					t.Fatalf("ChatStream() = %q, backup calls = %d, want backup-model / 1", resp.Content, backup.calls)
				}
			})
		}
	}
}

func TestCodexRouterAllBlockedErrorKeepsItsMessage(t *testing.T) {
	_, err := blockedRouter(t, "priority_order", "reauth", "exhausted").Chat(context.Background(), ChatRequest{})
	want := "no route-eligible chatgpt_oauth providers available: acct-0:reauth, acct-1:exhausted"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestModelFallbackTakesOverOnCodexResponseFailedBeforeAnyOutput(t *testing.T) {
	for name, ev := range map[string]codexSSEEvent{
		"overloaded message": responseFailed("", "Our servers are currently overloaded. Please try again later."),
		"overloaded code":    responseFailed("server_is_overloaded", "try later"),
		"rate limit code":    responseFailed("rate_limit_exceeded", "Rate limit reached"),
		"usage limit code":   responseFailed("usage_limit_reached", "The usage limit has been reached"),
		"quota code":         responseFailed("insufficient_quota", "You exceeded your current quota"),
	} {
		t.Run(name, func(t *testing.T) {
			fb, backup := fallbackOver(codexOn(codexFailedServer(t, ev)))
			resp, err := fb.ChatStream(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, func(StreamChunk) {})
			if err != nil {
				t.Fatalf("ChatStream() error = %v, want the fallback candidate to answer", err)
			}
			if resp.Content != "backup-model" || backup.calls != 1 {
				t.Fatalf("ChatStream() = %q, backup calls = %d, want backup-model / 1", resp.Content, backup.calls)
			}
		})
	}
}

func TestModelFallbackStaysOutOfErrorsThatAreNotCapacity(t *testing.T) {
	cases := map[string]*httptest.Server{
		"bad prompt":       codexFailedServer(t, responseFailed("invalid_prompt", "Your prompt was flagged")),
		"context overflow": codexFailedServer(t, responseFailed("context_length_exceeded", "Your input exceeds the context window of this model.")),
		"no code":          codexFailedServer(t, responseFailed("", "")),
		"overload after output": codexFailedServer(t,
			textDelta("partial answer"),
			responseFailed("server_is_overloaded", "Our servers are currently overloaded."),
		),
		"unsupported model 400": httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"detail":"The 'gpt-x' model is not supported when using Codex with a ChatGPT account."}`, http.StatusBadRequest)
		})),
	}
	for name, srv := range cases {
		t.Run(name, func(t *testing.T) {
			defer srv.Close()
			fb, backup := fallbackOver(codexOn(srv))
			_, err := fb.ChatStream(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, func(StreamChunk) {})
			if err == nil {
				t.Fatal("ChatStream() error = nil, want the original error")
			}
			var summary *FailoverSummaryError
			if errors.As(err, &summary) {
				t.Fatalf("ChatStream() error = %v, want it returned as is, not as a failover summary", err)
			}
			if backup.calls != 0 {
				t.Fatalf("backup calls = %d, want 0", backup.calls)
			}
		})
	}
}

func TestClassifyTypedCodexErrors(t *testing.T) {
	c := NewDefaultClassifier()
	cases := []struct {
		name string
		err  error
		want FailoverReason
	}{
		{"all exhausted", &RouteUnavailableError{Blocked: []RouteBlock{{"a", "exhausted"}, {"b", "exhausted"}}}, FailoverRateLimit},
		{"exhausted and reauth", &RouteUnavailableError{Blocked: []RouteBlock{{"a", "exhausted"}, {"b", "reauth"}}}, FailoverRateLimit},
		{"all billing", &RouteUnavailableError{Blocked: []RouteBlock{{"a", "billing"}}}, FailoverBilling},
		{"all credentials", &RouteUnavailableError{Blocked: []RouteBlock{{"a", "reauth"}, {"b", "forbidden"}}}, FailoverAuth},
		{"no account at all", &RouteUnavailableError{}, FailoverAuth},
		{"wrapped", fmt.Errorf("agent run: %w", &RouteUnavailableError{Blocked: []RouteBlock{{"a", "exhausted"}}}), FailoverRateLimit},
		{"rate limit code", &CodexResponseFailedError{Code: "rate_limit_exceeded"}, FailoverRateLimit},
		{"quota code", &CodexResponseFailedError{Code: "insufficient_quota"}, FailoverBilling},
		{"overloaded text", &CodexResponseFailedError{Message: "Our servers are currently overloaded."}, FailoverOverloaded},
		{"server_error stays unknown", &CodexResponseFailedError{Code: "server_error", Message: "An error occurred"}, FailoverUnknown},
		{"bad prompt stays unknown", &CodexResponseFailedError{Code: "invalid_prompt"}, FailoverUnknown},
		{"plain error stays unknown", errors.New("no route-eligible chatgpt_oauth providers available"), FailoverUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyHTTPError(c, tc.err)
			if got.Kind != "reason" || got.Reason != tc.want {
				t.Fatalf("ClassifyHTTPError() = %+v, want reason %q", got, tc.want)
			}
		})
	}
}

func TestCodexResponseFailedErrorMessages(t *testing.T) {
	cases := map[string]*CodexResponseFailedError{
		"codex: response failed during generation":    {},
		"codex: response failed: rate_limit_exceeded": {Code: "rate_limit_exceeded"},
		"codex: response failed: slow down":           {Code: "rate_limit_exceeded", Message: "slow down"},
	}
	for want, e := range cases {
		if e.Error() != want {
			t.Errorf("Error() = %q, want %q", e.Error(), want)
		}
	}
}
