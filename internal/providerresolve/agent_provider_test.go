package providerresolve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/store"
)

type testTokenSource struct {
	token string
}

func (s *testTokenSource) Token() (string, error) {
	return s.token, nil
}

func (s *testTokenSource) RouteEligibility(context.Context) providers.RouteEligibility {
	return providers.RouteEligibility{Class: providers.RouteEligibilityHealthy}
}

type stubProvider struct {
	name  string
	model string
}

func (p *stubProvider) Chat(context.Context, providers.ChatRequest) (*providers.ChatResponse, error) {
	return &providers.ChatResponse{FinishReason: "stop"}, nil
}

func (p *stubProvider) ChatStream(context.Context, providers.ChatRequest, func(providers.StreamChunk)) (*providers.ChatResponse, error) {
	return &providers.ChatResponse{FinishReason: "stop"}, nil
}

func (p *stubProvider) DefaultModel() string { return p.model }
func (p *stubProvider) Name() string         { return p.name }

func TestResolveConfiguredProviderKeepsNonCodexBase(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	base := &stubProvider{name: "anthropic", model: "claude-sonnet-4"}
	registry.RegisterForTenant(tenantID, base)
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex-backup",
		&testTokenSource{token: "backup-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	))

	agent := &store.AgentData{
		TenantID: tenantID,
		Provider: "anthropic",
		ChatGPTOAuthRouting: json.RawMessage(`{
			"strategy": "round_robin",
			"extra_provider_names": ["openai-codex-backup"]
		}`),
	}

	resolved, err := ResolveConfiguredProvider(registry, agent)
	if err != nil {
		t.Fatalf("ResolveConfiguredProvider() error = %v", err)
	}
	if resolved != base {
		t.Fatalf("ResolveConfiguredProvider() returned %T, want original non-Codex provider", resolved)
	}
}

func TestResolveConfiguredProviderUsesRouterForCodexAgents(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex",
		&testTokenSource{token: "primary-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	))
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex-backup",
		&testTokenSource{token: "backup-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	))

	agent := &store.AgentData{
		TenantID: tenantID,
		Provider: "openai-codex",
		ChatGPTOAuthRouting: json.RawMessage(`{
			"strategy": "round_robin",
			"extra_provider_names": ["openai-codex-backup"]
		}`),
	}

	resolved, err := ResolveConfiguredProvider(registry, agent)
	if err != nil {
		t.Fatalf("ResolveConfiguredProvider() error = %v", err)
	}
	router, ok := resolved.(*providers.ChatGPTOAuthRouter)
	if !ok {
		t.Fatalf("ResolveConfiguredProvider() returned %T, want *providers.ChatGPTOAuthRouter", resolved)
	}
	if !router.HasAvailableProviders() {
		t.Fatal("router.HasAvailableProviders() = false, want true")
	}
	if router.Name() != "openai-codex" {
		t.Fatalf("router.Name() = %q, want %q", router.Name(), "openai-codex")
	}
}

func TestResolveConfiguredProviderUsesProviderDefaultsWhenAgentHasNoOverride(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex",
		&testTokenSource{token: "primary-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	).WithRoutingDefaults(store.ChatGPTOAuthStrategyRoundRobin, []string{"openai-codex-backup"}))
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex-backup",
		&testTokenSource{token: "backup-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	))

	agent := &store.AgentData{
		TenantID: tenantID,
		Provider: "openai-codex",
	}

	resolved, err := ResolveConfiguredProvider(registry, agent)
	if err != nil {
		t.Fatalf("ResolveConfiguredProvider() error = %v", err)
	}
	router, ok := resolved.(*providers.ChatGPTOAuthRouter)
	if !ok {
		t.Fatalf("ResolveConfiguredProvider() returned %T, want *providers.ChatGPTOAuthRouter", resolved)
	}
	if !router.HasAvailableProviders() {
		t.Fatal("router.HasAvailableProviders() = false, want true")
	}
}

func TestResolveConfiguredProviderKeepsExplicitSingleAccountOverride(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	baseProvider := providers.NewCodexProvider(
		"openai-codex",
		&testTokenSource{token: "primary-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	).WithRoutingDefaults(store.ChatGPTOAuthStrategyRoundRobin, []string{"openai-codex-backup"})
	registry.RegisterForTenant(tenantID, baseProvider)
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex-backup",
		&testTokenSource{token: "backup-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	))

	agent := &store.AgentData{
		TenantID: tenantID,
		Provider: "openai-codex",
		ChatGPTOAuthRouting: json.RawMessage(`{
			"strategy": "manual"
		}`),
	}

	resolved, err := ResolveConfiguredProvider(registry, agent)
	if err != nil {
		t.Fatalf("ResolveConfiguredProvider() error = %v", err)
	}
	router, ok := resolved.(*providers.ChatGPTOAuthRouter)
	if !ok {
		t.Fatalf("ResolveConfiguredProvider() returned %T, want *providers.ChatGPTOAuthRouter", resolved)
	}
	if router.Name() != "openai-codex" {
		t.Fatalf("router.Name() = %q, want %q", router.Name(), "openai-codex")
	}
}

type blockedTokenSource struct {
	token string
}

func (s *blockedTokenSource) Token() (string, error) {
	return s.token, nil
}

func (s *blockedTokenSource) RouteEligibility(context.Context) providers.RouteEligibility {
	return providers.RouteEligibility{Class: providers.RouteEligibilityBlocked, Reason: "reauth"}
}

func TestResolveConfiguredProviderReturnsRouterEvenWhenPrimaryNeedsFailover(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex",
		&blockedTokenSource{token: "primary-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	))
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"openai-codex-backup",
		&testTokenSource{token: "backup-token"},
		"http://127.0.0.1",
		"gpt-5.4",
	))

	agent := &store.AgentData{
		TenantID: tenantID,
		Provider: "openai-codex",
		ChatGPTOAuthRouting: json.RawMessage(`{
			"strategy": "round_robin",
			"extra_provider_names": ["openai-codex-backup"]
		}`),
	}

	resolved, err := ResolveConfiguredProvider(registry, agent)
	if err != nil {
		t.Fatalf("ResolveConfiguredProvider() error = %v", err)
	}
	if _, ok := resolved.(*providers.ChatGPTOAuthRouter); !ok {
		t.Fatalf("ResolveConfiguredProvider() returned %T, want *providers.ChatGPTOAuthRouter", resolved)
	}
}

func TestResolveAgentProviderWrapsModelFallback(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	base := &stubProvider{name: "primary", model: "primary-model"}
	backup := &stubProvider{name: "backup", model: "backup-default"}
	registry.RegisterForTenant(tenantID, base)
	registry.RegisterForTenant(tenantID, backup)

	agent := &store.AgentData{
		TenantID: tenantID,
		Provider: "primary",
		Model:    "primary-model",
		ModelFallback: json.RawMessage(`{
			"enabled": true,
			"strategy": "priority_order",
			"candidates": [
				{"provider": "backup", "model": "backup-model"}
			]
		}`),
	}

	resolved, err := ResolveAgentProvider(registry, agent)
	if err != nil {
		t.Fatalf("ResolveAgentProvider() error = %v", err)
	}
	fallback, ok := resolved.(*providers.ModelFallbackProvider)
	if !ok {
		t.Fatalf("ResolveAgentProvider() returned %T, want *providers.ModelFallbackProvider", resolved)
	}
	if fallback.PrimaryProvider() != base {
		t.Fatalf("PrimaryProvider() = %T, want original base provider", fallback.PrimaryProvider())
	}
}

func codexServer(t *testing.T, hits *atomic.Int32, limited bool) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			return
		}
		hits.Add(1)
		if limited {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"type":"usage_limit_reached"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"pooled\"}\n\n"+
			"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	t.Cleanup(server.Close)
	return server.URL
}

type limitedProvider struct{ stubProvider }

func (p *limitedProvider) Chat(context.Context, providers.ChatRequest) (*providers.ChatResponse, error) {
	return nil, &providers.HTTPError{Status: http.StatusTooManyRequests, Body: "weekly limit"}
}

func fallbackAgent(tenantID uuid.UUID, candidates string) *store.AgentData {
	return &store.AgentData{
		TenantID:      tenantID,
		Provider:      "primary",
		Model:         "primary-model",
		ModelFallback: json.RawMessage(`{"enabled":true,"candidates":[` + candidates + `]}`),
	}
}

func TestResolveAgentProviderFallbackCandidateUsesItsCodexPool(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	var ownerHits, memberHits atomic.Int32
	registry.RegisterForTenant(tenantID, &limitedProvider{stubProvider{name: "primary", model: "primary-model"}})
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"pool-owner", &testTokenSource{token: "t"}, codexServer(t, &ownerHits, true), "",
	).WithRoutingDefaults(store.ChatGPTOAuthStrategyPriority, []string{"not-registered", "pool-member"}))
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"pool-member", &testTokenSource{token: "t"}, codexServer(t, &memberHits, false), "",
	))

	resolved, err := ResolveAgentProvider(registry, fallbackAgent(tenantID, `{"provider":"pool-owner","model":"gpt-5.4"}`))
	if err != nil {
		t.Fatalf("ResolveAgentProvider() error = %v", err)
	}
	resp, err := resolved.Chat(context.Background(), providers.ChatRequest{})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Content != "pooled" || ownerHits.Load() == 0 || memberHits.Load() != 1 {
		t.Fatalf("content = %q, owner hits = %d, member hits = %d", resp.Content, ownerHits.Load(), memberHits.Load())
	}
}

func TestResolveAgentProviderFallbackMovesPastABlockedPool(t *testing.T) {
	tenantID := uuid.New()
	registry := providers.NewRegistry(nil)
	var lastHits atomic.Int32
	registry.RegisterForTenant(tenantID, &limitedProvider{stubProvider{name: "primary", model: "primary-model"}})
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"pool-owner", &blockedTokenSource{token: "t"}, "http://127.0.0.1:0", "",
	).WithRoutingDefaults(store.ChatGPTOAuthStrategyPriority, []string{"pool-member"}))
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"pool-member", &blockedTokenSource{token: "t"}, "http://127.0.0.1:0", "",
	))
	registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
		"last", &testTokenSource{token: "t"}, codexServer(t, &lastHits, false), "",
	))

	resolved, err := ResolveAgentProvider(registry, fallbackAgent(tenantID,
		`{"provider":"pool-owner","model":"gpt-5.4"},{"provider":"last","model":"gpt-5.4"}`))
	if err != nil {
		t.Fatalf("ResolveAgentProvider() error = %v", err)
	}
	if _, err := resolved.Chat(context.Background(), providers.ChatRequest{}); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if lastHits.Load() != 1 {
		t.Fatalf("last candidate hits = %d, want 1", lastHits.Load())
	}
}

type brokenTokenSource struct{}

func (brokenTokenSource) Token() (string, error) { return "", errors.New("invalid_grant") }

func TestResolveAgentProviderFallbackMovesPastABrokenPoolMember(t *testing.T) {
	unsupported := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"model is not supported"}}`)
	}))
	t.Cleanup(unsupported.Close)

	for name, member := range map[string]*providers.CodexProvider{
		"model not supported": providers.NewCodexProvider("pool-member", &testTokenSource{token: "t"}, unsupported.URL, ""),
		"token refresh error": providers.NewCodexProvider("pool-member", brokenTokenSource{}, unsupported.URL, ""),
	} {
		t.Run(name, func(t *testing.T) {
			tenantID := uuid.New()
			registry := providers.NewRegistry(nil)
			var ownerHits, lastHits atomic.Int32
			registry.RegisterForTenant(tenantID, &limitedProvider{stubProvider{name: "primary", model: "primary-model"}})
			registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
				"pool-owner", &testTokenSource{token: "t"}, codexServer(t, &ownerHits, true), "",
			).WithRoutingDefaults(store.ChatGPTOAuthStrategyPriority, []string{"pool-member"}))
			registry.RegisterForTenant(tenantID, member)
			registry.RegisterForTenant(tenantID, providers.NewCodexProvider(
				"last", &testTokenSource{token: "t"}, codexServer(t, &lastHits, false), "",
			))

			resolved, err := ResolveAgentProvider(registry, fallbackAgent(tenantID,
				`{"provider":"pool-owner","model":"gpt-5.4"},{"provider":"last","model":"gpt-5.4"}`))
			if err != nil {
				t.Fatalf("ResolveAgentProvider() error = %v", err)
			}
			if _, err := resolved.Chat(context.Background(), providers.ChatRequest{}); err != nil {
				t.Fatalf("Chat() error = %v", err)
			}
			if lastHits.Load() != 1 {
				t.Fatalf("last candidate hits = %d, want 1", lastHits.Load())
			}
		})
	}
}
