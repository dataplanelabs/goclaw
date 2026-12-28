package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestChatGPTOAuthRouterReturnsTheCancelWhenTheRunIsStopped(t *testing.T) {
	for name, answering := range map[string]bool{"before the response": false, "during the response": true} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer owner.Close()
			release := make(chan struct{})
			member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					return
				}
				if answering {
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
				}
				cancel()
				<-release
			}))
			defer member.Close()
			defer close(release)

			tenantID := uuid.New()
			registry := NewRegistry(nil)
			registry.RegisterForTenant(tenantID, NewCodexProvider("owner", &staticTokenSource{token: "t"}, owner.URL, ""))
			registry.RegisterForTenant(tenantID, NewCodexProvider("member", &staticTokenSource{token: "t"}, member.URL, ""))
			router := NewChatGPTOAuthRouter(tenantID, registry, "owner", chatGPTOAuthStrategyPriorityOrder, []string{"member"})

			if _, err := router.Chat(ctx, ChatRequest{}); !errors.Is(err, context.Canceled) {
				t.Fatalf("Chat() error = %v, want context canceled", err)
			}
		})
	}
}

func TestChatGPTOAuthRouterAsksTheContextAfterAFailedAttempt(t *testing.T) {
	closedBody := errors.New("member: stream read error: http: read on closed response body")
	limit := &HTTPError{Status: http.StatusTooManyRequests}

	for _, tc := range []struct {
		name     string
		errs     []error
		deadline bool
		want     error
	}{
		{name: "stopped, closed body after a limit", errs: []error{limit, closedBody}, want: context.Canceled},
		{name: "stopped, closed body on the first account", errs: []error{closedBody}, want: context.Canceled},
		{name: "stopped, no further account is tried", errs: []error{limit}, want: context.Canceled},
		{name: "deadline passed, earlier failure kept", errs: []error{limit, closedBody}, deadline: true, want: limit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenantID := uuid.New()
			registry := NewRegistry(nil)
			for _, name := range []string{"a", "b", "c"} {
				registry.RegisterForTenant(tenantID, NewCodexProvider(name, &staticTokenSource{token: "t"}, "http://127.0.0.1:0", ""))
			}
			router := NewChatGPTOAuthRouter(tenantID, registry, "a", chatGPTOAuthStrategyPriorityOrder, []string{"b", "c"})

			ctx, cancel := context.WithCancel(context.Background())
			if tc.deadline {
				ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
			}
			defer cancel()

			attempts, streamed := 0, false
			_, err := router.call(ctx, &streamed, func(Provider) (*ChatResponse, error) {
				attempts++
				if attempts == len(tc.errs) {
					if tc.deadline {
						<-ctx.Done()
					} else {
						cancel()
					}
				}
				return nil, tc.errs[min(attempts, len(tc.errs))-1]
			})
			if !errors.Is(err, tc.want) || attempts != len(tc.errs) {
				t.Fatalf("call() error = %v after %d attempts, want %v after %d", err, attempts, tc.want, len(tc.errs))
			}
		})
	}
}
