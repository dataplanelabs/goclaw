package providers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func TestChatGPTOAuthRouterKeepsTheAccountOnceOutputWasStreamed(t *testing.T) {
	const completed = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
	delta := func(text string) string {
		return "data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + text + "\"}\n\n"
	}

	for _, tc := range []struct {
		name, ownerSends, wantStream string
		wantMemberHits               int32
		wantErr                      bool
	}{
		{name: "cut after output", ownerSends: delta("partial "), wantStream: "partial ", wantErr: true},
		{name: "cut before output", ownerSends: ": open\n\n", wantStream: "full", wantMemberHits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var memberHits atomic.Int32
			owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Length", "10000")
				io.WriteString(w, tc.ownerSends)
			}))
			defer owner.Close()
			member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					return
				}
				memberHits.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, delta("full")+completed)
			}))
			defer member.Close()

			tenantID := uuid.New()
			registry := NewRegistry(nil)
			registry.RegisterForTenant(tenantID, NewCodexProvider("owner", &staticTokenSource{token: "t"}, owner.URL, ""))
			registry.RegisterForTenant(tenantID, NewCodexProvider("member", &staticTokenSource{token: "t"}, member.URL, ""))
			router := NewChatGPTOAuthRouter(tenantID, registry, "owner", chatGPTOAuthStrategyPriorityOrder, []string{"member"})

			var streamed string
			_, err := router.ChatStream(context.Background(), ChatRequest{}, func(c StreamChunk) { streamed += c.Content })
			if (err != nil) != tc.wantErr {
				t.Fatalf("ChatStream() error = %v, want error %v", err, tc.wantErr)
			}
			if streamed != tc.wantStream || memberHits.Load() != tc.wantMemberHits {
				t.Errorf("streamed = %q, member hits = %d; want %q, %d", streamed, memberHits.Load(), tc.wantStream, tc.wantMemberHits)
			}
		})
	}
}
