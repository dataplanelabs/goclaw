package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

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
			member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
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
