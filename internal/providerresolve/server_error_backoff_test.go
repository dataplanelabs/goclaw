package providerresolve

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/store"
)

func parsedFallback(t *testing.T, raw string) *store.ModelFallbackConfig {
	t.Helper()
	a := &store.AgentData{ModelFallback: json.RawMessage(raw)}
	cfg := a.ParseModelFallback()
	if cfg == nil {
		t.Fatalf("ParseModelFallback returned nil for %s", raw)
	}
	return cfg
}

func TestServerErrorBackoffFromAgentConfig(t *testing.T) {
	const cands = `"enabled": true, "candidates": [{"provider": "backup-llm", "model": "model-b"}]`
	cases := []struct {
		name string
		raw  string
		want providers.ServerErrorBackoff
	}{
		{"absent keys use the default", `{` + cands + `}`, providers.DefaultServerErrorBackoff()},
		{"retries and backoff set", `{` + cands + `, "server_error_retries": 3, "server_error_backoff": "4s"}`, providers.ServerErrorBackoff{Retries: 3, Base: 4 * time.Second}},
		{"zero retries turns the wait off", `{` + cands + `, "server_error_retries": 0}`, providers.ServerErrorBackoff{Retries: 0, Base: providers.DefaultServerErrorBase}},
		{"bad duration falls back to the default", `{` + cands + `, "server_error_backoff": "soon"}`, providers.DefaultServerErrorBackoff()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := serverErrorBackoff(parsedFallback(t, tc.raw)); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
