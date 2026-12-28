package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nextlevelbuilder/goclaw/internal/pipeline"
	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/store"
	"github.com/nextlevelbuilder/goclaw/internal/tracing"
)

type labelTraceStore struct {
	store.TracingStore
	mu      sync.Mutex
	span    store.SpanData
	updates map[string]any
}

func (s *labelTraceStore) BatchCreateSpans(_ context.Context, spans []store.SpanData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.span = spans[0]
	return nil
}

func (s *labelTraceStore) UpdateSpan(_ context.Context, _ uuid.UUID, updates map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updates = updates
	return nil
}

func (s *labelTraceStore) BatchUpdateTraceAggregates(context.Context, uuid.UUID) error { return nil }

func (s *labelTraceStore) DeleteTracesOlderThan(context.Context, time.Time) (int64, error) {
	return 0, nil
}

func (s *labelTraceStore) column(name, started string) string {
	if v, ok := s.updates[name].(string); ok {
		return v
	}
	return started
}

type labelSessionStore struct {
	nopSessionStore
	model, provider string
}

func (s *labelSessionStore) UpdateMetadata(_ context.Context, _, model, provider, _ string) {
	s.model, s.provider = model, provider
}

type labelProvider struct {
	name    string
	limited bool
}

func (p *labelProvider) Chat(context.Context, providers.ChatRequest) (*providers.ChatResponse, error) {
	if p.limited {
		return nil, &providers.HTTPError{Status: http.StatusTooManyRequests, Body: "limit"}
	}
	return &providers.ChatResponse{Content: "ok", FinishReason: "stop"}, nil
}

func (p *labelProvider) ChatStream(ctx context.Context, req providers.ChatRequest, _ func(providers.StreamChunk)) (*providers.ChatResponse, error) {
	return p.Chat(ctx, req)
}

func (p *labelProvider) DefaultModel() string { return "" }
func (p *labelProvider) Name() string         { return p.name }

type labelToken struct{}

func (labelToken) Token() (string, error) { return "t", nil }

func labelPool(t *testing.T) providers.Provider {
	t.Helper()
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	for name, limited := range map[string]bool{"pool-owner": true, "pool-member": false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if limited {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		}))
		t.Cleanup(server.Close)
		registry.RegisterForTenant(tenantID, providers.NewCodexProvider(name, labelToken{}, server.URL, ""))
	}
	return providers.NewChatGPTOAuthRouter(tenantID, registry, "pool-owner", store.ChatGPTOAuthStrategyPriority, []string{"pool-member"})
}

func labelFallback(primaryLimited, backupLimited bool, backup providers.Provider) providers.Provider {
	if backup == nil {
		backup = &labelProvider{name: "backup", limited: backupLimited}
	}
	return providers.NewModelFallbackProvider(
		providers.FallbackCandidate{ProviderName: "primary", Model: "model-a", Provider: &labelProvider{name: "primary", limited: primaryLimited}},
		[]providers.FallbackCandidate{{ProviderName: "backup", Model: "model-b", Provider: backup}},
		0, false,
	)
}

func TestSpanAndSessionNameTheServingProvider(t *testing.T) {
	for _, tc := range []struct {
		name            string
		provider        func(*testing.T) providers.Provider
		stream          bool
		wantErr         bool
		provider_, want string
	}{
		{name: "primary serves", provider: func(*testing.T) providers.Provider { return labelFallback(false, false, nil) }, provider_: "primary", want: "model-a"},
		{name: "fallback serves", provider: func(*testing.T) providers.Provider { return labelFallback(true, false, nil) }, provider_: "backup", want: "model-b"},
		{name: "fallback serves streaming", provider: func(*testing.T) providers.Provider { return labelFallback(true, false, nil) }, stream: true, provider_: "backup", want: "model-b"},
		{name: "all fail", provider: func(*testing.T) providers.Provider { return labelFallback(true, true, nil) }, wantErr: true, provider_: "primary", want: "model-a"},
		{name: "pool fails over", provider: labelPool, provider_: "pool-member", want: "model-a"},
		{name: "pool as fallback candidate", provider: func(t *testing.T) providers.Provider { return labelFallback(true, false, labelPool(t)) }, provider_: "pool-member", want: "model-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			traces := &labelTraceStore{}
			collector := tracing.NewCollector(traces)
			collector.Start()
			ctx := tracing.WithTraceID(tracing.WithCollector(context.Background(), collector), uuid.New())

			sessions := &labelSessionStore{}
			provider := tc.provider(t)
			loop := &Loop{id: "agent", provider: provider, model: "model-a", sessions: sessions}
			req := &RunRequest{SessionKey: "s", Stream: tc.stream}
			callbacks := loop.pipelineCallbacks(req, &runState{})

			state := pipeline.NewRunState(&pipeline.RunInput{SessionKey: "s"}, nil, "model-a", provider)
			_, err := callbacks.callLLM(ctx, state, providers.ChatRequest{Model: "model-a"})
			if (err != nil) != tc.wantErr {
				t.Fatalf("callLLM error = %v, want error %v", err, tc.wantErr)
			}
			if err := callbacks.updateMetadata(ctx, "s", providers.Usage{}); err != nil {
				t.Fatal(err)
			}
			collector.Stop()

			gotProvider := traces.column("provider", traces.span.Provider)
			gotModel := traces.column("model", traces.span.Model)
			if gotProvider != tc.provider_ || gotModel != tc.want {
				t.Errorf("span = %s/%s, want %s/%s", gotProvider, gotModel, tc.provider_, tc.want)
			}
			if name, want := traces.column("name", traces.span.Name), tc.provider_+"/"+tc.want+" #1"; !tc.wantErr && name != want {
				t.Errorf("span name = %q, want %q", name, want)
			}
			if !tc.wantErr && (sessions.provider != tc.provider_ || sessions.model != tc.want) {
				t.Errorf("session = %s/%s, want %s/%s", sessions.provider, sessions.model, tc.provider_, tc.want)
			}
		})
	}
}
