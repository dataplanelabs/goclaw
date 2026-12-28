package providers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStreamStoppedMidwayEndsAsCancelled(t *testing.T) {
	for name, tc := range map[string]struct {
		firstEvent string
		provider   func(url string) Provider
	}{
		"codex": {
			firstEvent: `data: {"type":"response.output_text.delta","delta":"a"}`,
			provider: func(url string) Provider {
				return NewCodexProvider("codex", &staticTokenSource{token: "t"}, url, "")
			},
		},
		"openai": {
			firstEvent: `data: {"choices":[{"delta":{"content":"a"}}]}`,
			provider:   func(url string) Provider { return NewOpenAIProvider("openai", "k", url, "m") },
		},
		"anthropic": {
			firstEvent: "event: content_block_delta\ndata: " + `{"index":0,"delta":{"type":"text_delta","text":"a"}}`,
			provider:   func(url string) Provider { return NewAnthropicProvider("k", WithAnthropicBaseURL(url)) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, tc.firstEvent+"\n\n")
				w.(http.Flusher).Flush()
				<-release
			}))
			defer server.Close()
			defer close(release)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := tc.provider(server.URL).ChatStream(ctx, ChatRequest{}, func(StreamChunk) { cancel() })
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("ChatStream() error = %v, want context canceled", err)
			}
		})
	}
}
