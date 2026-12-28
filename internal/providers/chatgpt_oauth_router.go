package providers

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
)

const chatGPTOAuthStrategyRoundRobin = "round_robin"
const chatGPTOAuthStrategyPriorityOrder = "priority_order"

// Modality keys used to scope round-robin counters so that chat and image
// traffic rotate independently within the same pool. See registry.RoundRobinNext.
const (
	chatGPTOAuthModalityChat  = "chat"
	chatGPTOAuthModalityImage = "image"
)

// ChatGPTOAuthRouter routes a ChatGPT OAuth-backed agent across multiple
// authenticated Codex providers while keeping the agent's primary provider as
// the preferred/default account.
type ChatGPTOAuthRouter struct {
	tenantID            uuid.UUID
	registry            *Registry
	defaultProviderName string
	extraProviderNames  []string
	strategy            string
}

// RouteBlock is one pool account the router skipped, with the reason it was blocked.
type RouteBlock struct {
	Provider string
	Reason   string
}

// RouteUnavailableError means the router has no account to send the request to.
// Nothing was sent upstream, so the model fallback may take over.
type RouteUnavailableError struct {
	Blocked []RouteBlock // empty: no authenticated account is registered
}

func (e *RouteUnavailableError) Error() string {
	if len(e.Blocked) == 0 {
		return "no authenticated chatgpt_oauth providers available"
	}
	parts := make([]string, 0, len(e.Blocked))
	for _, b := range e.Blocked {
		parts = append(parts, formatRouteBlockReason(b.Provider, b.Reason))
	}
	return "no route-eligible chatgpt_oauth providers available: " + strings.Join(parts, ", ")
}

// FailoverReason picks the reason that sets the cooldown: billing and credential
// problems last longer, quota exhaustion is rechecked soon.
func (e *RouteUnavailableError) FailoverReason() FailoverReason {
	if len(e.Blocked) == 0 {
		return FailoverAuth
	}
	allBilling, allAuth := true, true
	for _, b := range e.Blocked {
		allBilling = allBilling && b.Reason == "billing"
		switch b.Reason {
		case "reauth", "forbidden", "needs_setup", "disabled":
		default:
			allAuth = false
		}
	}
	switch {
	case allBilling:
		return FailoverBilling
	case allAuth:
		return FailoverAuth
	}
	return FailoverRateLimit
}

type chatGPTOAuthRouteCandidate struct {
	provider    Provider
	eligibility RouteEligibility
}

// NewChatGPTOAuthRouter creates a provider wrapper for agent-side ChatGPT OAuth routing.
func NewChatGPTOAuthRouter(
	tenantID uuid.UUID,
	registry *Registry,
	defaultProviderName string,
	strategy string,
	extraProviderNames []string,
) *ChatGPTOAuthRouter {
	return &ChatGPTOAuthRouter{
		tenantID:            tenantID,
		registry:            registry,
		defaultProviderName: defaultProviderName,
		extraProviderNames:  extraProviderNames,
		strategy:            strategy,
	}
}

func (p *ChatGPTOAuthRouter) Name() string {
	selection, err := p.orderedProviders(context.Background(), chatGPTOAuthModalityChat, false)
	if err != nil || len(selection) == 0 {
		return p.defaultProviderName
	}
	return selection[0].Name()
}

func (p *ChatGPTOAuthRouter) DefaultModel() string {
	selection, err := p.orderedProviders(context.Background(), chatGPTOAuthModalityChat, false)
	if err != nil || len(selection) == 0 {
		return ""
	}
	return selection[0].DefaultModel()
}

func (p *ChatGPTOAuthRouter) SupportsThinking() bool { return true }

func (p *ChatGPTOAuthRouter) HasRegisteredProviders() bool {
	return len(p.registeredProviders()) > 0
}

// HasAvailableProviders reports whether at least one registered Codex provider is
// route-eligible right now after auth/quota readiness filtering.
func (p *ChatGPTOAuthRouter) HasAvailableProviders() bool {
	_, err := p.orderedProviders(context.Background(), chatGPTOAuthModalityChat, false)
	return err == nil
}

func (p *ChatGPTOAuthRouter) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	streamed := false
	return p.call(ctx, &streamed, func(provider Provider) (*ChatResponse, error) {
		return provider.Chat(ctx, req)
	})
}

func (p *ChatGPTOAuthRouter) ChatStream(ctx context.Context, req ChatRequest, onChunk func(StreamChunk)) (*ChatResponse, error) {
	streamed := false
	var forward func(StreamChunk)
	if onChunk != nil {
		forward = func(chunk StreamChunk) {
			streamed = streamed || chunk.HasOutput()
			onChunk(chunk)
		}
	}
	return p.call(ctx, &streamed, func(provider Provider) (*ChatResponse, error) {
		return provider.ChatStream(ctx, req, forward)
	})
}

func (p *ChatGPTOAuthRouter) call(ctx context.Context, streamed *bool, fn func(Provider) (*ChatResponse, error)) (*ChatResponse, error) {
	ordered, err := p.orderedProviders(ctx, chatGPTOAuthModalityChat, true)
	if err != nil {
		return nil, err
	}
	if observation := ChatGPTOAuthRoutingObservationFromContext(ctx); observation != nil {
		poolProviders := make([]string, 0, len(p.registeredProviders()))
		for _, provider := range p.registeredProviders() {
			poolProviders = append(poolProviders, provider.Name())
		}
		observation.SetPool(p.defaultProviderName, p.strategy, poolProviders)
	}
	var lastErr error
	for i, provider := range ordered {
		if observation := ChatGPTOAuthRoutingObservationFromContext(ctx); observation != nil {
			observation.RecordAttempt(provider.Name())
		}
		resp, callErr := fn(provider)
		if callErr == nil {
			if observation := ChatGPTOAuthRoutingObservationFromContext(ctx); observation != nil {
				observation.RecordSuccess(provider.Name())
			}
			return resp, nil
		}
		// An earlier account's failure must not replace a stop, whatever error the stop surfaced as.
		if errors.Is(ctx.Err(), context.Canceled) {
			slog.Info("chatgpt_oauth router: run stopped", "provider", provider.Name(), "error", callErr)
			return nil, ctx.Err()
		}
		// Another account would append its reply to the output already shown.
		if *streamed {
			return nil, callErr
		}
		if !IsRetryableError(callErr) || i == len(ordered)-1 {
			// An unclassified error would stop the model fallback that the earlier failure allows.
			if lastErr != nil && ClassifyHTTPError(NewDefaultClassifier(), callErr).Reason == FailoverUnknown {
				slog.Warn("chatgpt_oauth router: returning the earlier failure",
					"provider", provider.Name(), "error", callErr)
				return nil, lastErr
			}
			return nil, callErr
		}
		lastErr = callErr
		slog.Warn("chatgpt_oauth router failover",
			"from", provider.Name(),
			"to", ordered[i+1].Name(),
			"error", callErr,
		)
	}
	return nil, lastErr
}

func (p *ChatGPTOAuthRouter) orderedProviders(ctx context.Context, modality string, advance bool) ([]Provider, error) {
	candidates := p.routeCandidates(ctx)
	if len(candidates) == 0 {
		return nil, &RouteUnavailableError{}
	}

	if p.strategy == chatGPTOAuthStrategyPriorityOrder {
		return p.priorityOrderedProviders(candidates)
	}

	healthy := make([]Provider, 0, len(candidates))
	unknown := make([]Provider, 0, len(candidates))
	blocked := make([]RouteBlock, 0, len(candidates))
	for _, candidate := range candidates {
		switch candidate.eligibility.Class {
		case RouteEligibilityHealthy:
			healthy = append(healthy, candidate.provider)
		case RouteEligibilityBlocked:
			blocked = append(blocked, RouteBlock{Provider: candidate.provider.Name(), Reason: candidate.eligibility.Reason})
		default:
			unknown = append(unknown, candidate.provider)
		}
	}

	active := healthy
	fallback := unknown
	if len(active) == 0 {
		active = unknown
		fallback = nil
	}
	if len(active) == 0 {
		return nil, &RouteUnavailableError{Blocked: blocked}
	}
	if p.strategy != chatGPTOAuthStrategyRoundRobin || len(active) == 1 {
		ordered := append([]Provider(nil), active...)
		ordered = append(ordered, fallback...)
		return ordered, nil
	}

	start := p.registry.RoundRobinNext(p.tenantID, p.defaultProviderName, modality, len(active), advance)

	ordered := make([]Provider, 0, len(active)+len(fallback))
	ordered = append(ordered, active[start:]...)
	ordered = append(ordered, active[:start]...)
	ordered = append(ordered, fallback...)
	return ordered, nil
}

func (p *ChatGPTOAuthRouter) priorityOrderedProviders(candidates []chatGPTOAuthRouteCandidate) ([]Provider, error) {
	ordered := make([]Provider, 0, len(candidates))
	blocked := make([]RouteBlock, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.eligibility.Class == RouteEligibilityBlocked {
			blocked = append(blocked, RouteBlock{Provider: candidate.provider.Name(), Reason: candidate.eligibility.Reason})
			continue
		}
		ordered = append(ordered, candidate.provider)
	}
	if len(ordered) == 0 {
		return nil, &RouteUnavailableError{Blocked: blocked}
	}
	return ordered, nil
}

func (p *ChatGPTOAuthRouter) routeCandidates(ctx context.Context) []chatGPTOAuthRouteCandidate {
	registered := p.registeredProviders()
	candidates := make([]chatGPTOAuthRouteCandidate, 0, len(registered))
	for _, provider := range registered {
		eligibility := RouteEligibility{Class: RouteEligibilityHealthy}
		if aware, ok := provider.(RouteEligibilityAware); ok {
			eligibility = aware.RouteEligibility(ctx)
			if eligibility.Class == "" {
				eligibility.Class = RouteEligibilityUnknown
			}
		}
		candidates = append(candidates, chatGPTOAuthRouteCandidate{
			provider:    provider,
			eligibility: eligibility,
		})
	}
	return candidates
}

func (p *ChatGPTOAuthRouter) registeredProviders() []Provider {
	if p.registry == nil {
		return nil
	}
	names := make([]string, 0, 1+len(p.extraProviderNames))
	seen := make(map[string]bool, 1+len(p.extraProviderNames))
	appendName := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	appendName(p.defaultProviderName)
	for _, name := range p.extraProviderNames {
		appendName(name)
	}

	providers := make([]Provider, 0, len(names))
	for _, name := range names {
		provider, err := p.registry.GetForTenant(p.tenantID, name)
		if err != nil {
			continue
		}
		if _, ok := provider.(*CodexProvider); !ok {
			continue
		}
		providers = append(providers, provider)
	}
	return providers
}

func formatRouteBlockReason(providerName, reason string) string {
	if reason == "" {
		return providerName
	}
	return providerName + ":" + reason
}
