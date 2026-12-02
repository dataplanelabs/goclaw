package tools

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/config"
)

func registryWithCountingTools(t *testing.T, names ...string) (*Registry, map[string]*atomic.Int32) {
	t.Helper()
	reg := NewRegistry()
	calls := map[string]*atomic.Int32{}
	for _, n := range names {
		n := n
		c := &atomic.Int32{}
		calls[n] = c
		reg.Register(&mockTool{name: n, execFn: func(context.Context, map[string]any) *Result {
			c.Add(1)
			return NewResult("ran " + n)
		}})
	}
	return reg, calls
}

func TestBlockedTools_DirectNameIsRefusedAndNotExecuted(t *testing.T) {
	reg, calls := registryWithCountingTools(t, "mcp_misa_mcp__create_order", "mcp_misa_mcp__get_order")
	ctx := WithBlockedTools(context.Background(), []string{"mcp_misa_mcp__create_order"})

	res := reg.Execute(ctx, "mcp_misa_mcp__create_order", map[string]any{"x": 1})
	if !res.IsError || !strings.Contains(res.ForLLM, "blocked for this scheduled job") {
		t.Fatalf("result = %+v, want a blocked-tool error", res)
	}
	if calls["mcp_misa_mcp__create_order"].Load() != 0 {
		t.Fatal("the blocked tool ran")
	}

	ok := reg.Execute(ctx, "mcp_misa_mcp__get_order", map[string]any{"x": 1})
	if ok.IsError || calls["mcp_misa_mcp__get_order"].Load() != 1 {
		t.Fatalf("an unrelated tool must still run in the same run: %+v", ok)
	}
}

func TestBlockedTools_GlobBlocksEveryMatchOnly(t *testing.T) {
	reg, calls := registryWithCountingTools(t,
		"mcp_misa_mcp__create_order", "mcp_misa_mcp__bulk_create", "mcp_misa_mcp__update_order",
		"mcp_misa_mcp__get_order", "mcp_gws_mcp__create_thing")
	ctx := WithBlockedTools(context.Background(), []string{"mcp_misa_mcp__*create*", "mcp_misa_mcp__update_*"})

	blocked := []string{"mcp_misa_mcp__create_order", "mcp_misa_mcp__bulk_create", "mcp_misa_mcp__update_order"}
	for _, n := range blocked {
		if res := reg.Execute(ctx, n, map[string]any{"x": 1}); !res.IsError {
			t.Errorf("%s should be blocked", n)
		}
		if calls[n].Load() != 0 {
			t.Errorf("%s ran", n)
		}
	}
	for _, n := range []string{"mcp_misa_mcp__get_order", "mcp_gws_mcp__create_thing"} {
		if res := reg.Execute(ctx, n, map[string]any{"x": 1}); res.IsError {
			t.Errorf("%s should run: %s", n, res.ForLLM)
		}
	}
}

func TestBlockedTools_AliasToABlockedToolIsRefused(t *testing.T) {
	reg, calls := registryWithCountingTools(t, "mcp_misa_mcp__create_order")
	reg.RegisterAlias("create_order", "mcp_misa_mcp__create_order")
	ctx := WithBlockedTools(context.Background(), []string{"mcp_misa_mcp__create_order"})

	if res := reg.Execute(ctx, "create_order", map[string]any{"x": 1}); !res.IsError {
		t.Fatal("calling a blocked tool through its alias must be refused")
	}
	if calls["mcp_misa_mcp__create_order"].Load() != 0 {
		t.Fatal("the blocked tool ran through its alias")
	}
}

func TestBlockedTools_AbsentListChangesNothing(t *testing.T) {
	reg, calls := registryWithCountingTools(t, "mcp_misa_mcp__create_order")
	for _, ctx := range []context.Context{
		context.Background(),
		WithBlockedTools(context.Background(), nil),
		WithBlockedTools(context.Background(), []string{}),
	} {
		if res := reg.Execute(ctx, "mcp_misa_mcp__create_order", map[string]any{"x": 1}); res.IsError {
			t.Fatalf("unexpected error: %s", res.ForLLM)
		}
	}
	if calls["mcp_misa_mcp__create_order"].Load() != 3 {
		t.Fatal("tool did not run on every unblocked call")
	}
}

func TestBlockedTools_AgentPolicyStillApplies(t *testing.T) {
	reg, _ := registryWithCountingTools(t, "mcp_misa_mcp__create_order", "mcp_misa_mcp__get_order", "mcp_misa_mcp__delete_order")
	pe := NewPolicyEngine(&config.ToolsConfig{})
	pe.SetRegistry(reg)
	agentPolicy := &config.ToolPolicySpec{Deny: []string{"mcp_misa_mcp__delete_order"}}

	defs := pe.FilterTools(reg, "annhien-test", "provider-x", agentPolicy, nil, false, false)
	names := map[string]bool{}
	for _, d := range defs {
		names[d.Function.Name] = true
	}
	if names["mcp_misa_mcp__delete_order"] {
		t.Fatal("agent deny list no longer filters the tool definitions")
	}
	if !names["mcp_misa_mcp__create_order"] || !names["mcp_misa_mcp__get_order"] {
		t.Fatalf("agent policy hid tools it should not have: %v", names)
	}

	ctx := WithBlockedTools(context.Background(), []string{"mcp_misa_mcp__create_*"})
	if res := reg.Execute(ctx, "mcp_misa_mcp__create_order", map[string]any{"x": 1}); !res.IsError {
		t.Fatal("the per-run block must still apply on top of an agent policy that allows the tool")
	}
	if res := reg.Execute(ctx, "mcp_misa_mcp__get_order", map[string]any{"x": 1}); res.IsError {
		t.Fatalf("an allowed, unblocked tool failed: %s", res.ForLLM)
	}
}
