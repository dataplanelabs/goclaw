package providerresolve

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/store"
)

// ResolveConfiguredProvider resolves the provider an agent should actually use.
// It applies ChatGPT OAuth routing from the promoted agent routing field when present.
func ResolveConfiguredProvider(registry *providers.Registry, agent *store.AgentData) (providers.Provider, error) {
	if registry == nil || agent == nil {
		return nil, fmt.Errorf("provider registry unavailable")
	}

	baseProvider, baseErr := registry.GetForTenant(agent.TenantID, agent.Provider)
	if baseErr == nil {
		if _, ok := baseProvider.(*providers.CodexProvider); !ok {
			return baseProvider, nil
		}
	}
	if router := codexPoolRouter(registry, agent.TenantID, agent.Provider, baseProvider, agent.ParseChatGPTOAuthRouting()); router != nil {
		return router, nil
	}

	if baseErr == nil {
		return baseProvider, nil
	}
	return nil, baseErr
}

func codexPoolRouter(
	registry *providers.Registry,
	tenantID uuid.UUID,
	name string,
	baseProvider providers.Provider,
	agentRouting *store.ChatGPTOAuthRoutingConfig,
) providers.Provider {
	var providerDefaults *store.ChatGPTOAuthRoutingConfig
	if codex, ok := baseProvider.(*providers.CodexProvider); ok {
		if defaults := codex.RoutingDefaults(); defaults != nil {
			providerDefaults = &store.ChatGPTOAuthRoutingConfig{
				Strategy:           defaults.Strategy,
				ExtraProviderNames: defaults.ExtraProviderNames,
			}
		}
	}
	routing := store.ResolveEffectiveChatGPTOAuthRouting(providerDefaults, agentRouting)
	if routing == nil {
		return nil
	}
	router := providers.NewChatGPTOAuthRouter(tenantID, registry, name, routing.Strategy, routing.ExtraProviderNames)
	if !router.HasRegisteredProviders() {
		return nil
	}
	return router
}

// ResolveAgentProvider resolves the agent runtime provider, including generic
// per-agent model fallback when configured.
func ResolveAgentProvider(registry *providers.Registry, agent *store.AgentData) (providers.Provider, error) {
	baseProvider, err := ResolveConfiguredProvider(registry, agent)
	if err != nil {
		return nil, err
	}
	if registry == nil || agent == nil {
		return baseProvider, nil
	}
	fallbackCfg := agent.ParseModelFallback()
	if fallbackCfg == nil {
		return baseProvider, nil
	}
	candidates := make([]providers.FallbackCandidate, 0, len(fallbackCfg.Candidates))
	for _, candidate := range fallbackCfg.Candidates {
		provider, err := registry.GetForTenant(agent.TenantID, candidate.Provider)
		if err != nil || provider == nil {
			continue
		}
		// The agent's own routing override belongs to its primary; a candidate gets its provider's defaults.
		if router := codexPoolRouter(registry, agent.TenantID, candidate.Provider, provider, nil); router != nil {
			provider = router
		}
		candidates = append(candidates, providers.FallbackCandidate{
			ProviderName: candidate.Provider,
			Model:        candidate.Model,
			Provider:     provider,
		})
	}
	if len(candidates) == 0 {
		return baseProvider, nil
	}
	cooldownEnabled := true
	if fallbackCfg.CooldownEnabled != nil {
		cooldownEnabled = *fallbackCfg.CooldownEnabled
	}
	return providers.NewModelFallbackProvider(providers.FallbackCandidate{
		ProviderName: agent.Provider,
		Model:        agent.Model,
		Provider:     baseProvider,
	}, candidates, fallbackCfg.MaxAttempts, cooldownEnabled).
		WithServerErrorBackoff(serverErrorBackoff(fallbackCfg)), nil
}

func serverErrorBackoff(cfg *store.ModelFallbackConfig) providers.ServerErrorBackoff {
	b := providers.DefaultServerErrorBackoff()
	if cfg.ServerErrorRetries != nil {
		b.Retries = *cfg.ServerErrorRetries
	}
	if cfg.ServerErrorBackoff != "" {
		if d, err := time.ParseDuration(cfg.ServerErrorBackoff); err == nil {
			b.Base = d
		} else {
			slog.Warn("model_fallback: invalid server_error_backoff, using default", "value", cfg.ServerErrorBackoff)
		}
	}
	return b
}
