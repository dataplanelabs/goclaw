package agent

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/pipeline"
	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/tools"
)

type countingTool struct {
	name  string
	calls *atomic.Int32
}

func (c *countingTool) Name() string        { return c.name }
func (c *countingTool) Description() string { return "test tool" }
func (c *countingTool) Parameters() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (c *countingTool) Execute(context.Context, map[string]any) *tools.Result {
	c.calls.Add(1)
	return tools.NewResult("done " + c.name)
}

// A cron run (RunRequest.BlockedTools) goes through the same context setup and tool dispatch
// the pipeline uses: a blocked call comes back as an error message, the run then keeps going.
func TestCronRun_BlockedToolGetsErrorAndRunContinues(t *testing.T) {
	create := &countingTool{name: "mcp_misa_mcp__create_order", calls: &atomic.Int32{}}
	get := &countingTool{name: "mcp_misa_mcp__get_order", calls: &atomic.Int32{}}
	reg := tools.NewRegistry()
	reg.Register(create)
	reg.Register(get)

	l := NewLoop(LoopConfig{ID: "report-agent", Tools: reg})
	req := &RunRequest{
		RunID:        "cron:job-1",
		SessionKey:   "agent:report-agent:cron:job-1",
		SenderID:     "cron:job-1",
		Channel:      "cron",
		BlockedTools: []string{"mcp_misa_mcp__*create*"},
	}
	setup, err := l.injectContext(context.Background(), req)
	if err != nil {
		t.Fatalf("injectContext: %v", err)
	}
	ctx := setup.ctx
	exec := l.makeExecuteToolCall(req, &runState{})
	state := &pipeline.RunState{RunID: req.RunID}

	msgs, err := exec(ctx, state, providers.ToolCall{ID: "tc-1", Name: "mcp_misa_mcp__create_order", Arguments: map[string]any{"customer": "Customer A"}})
	if err != nil || len(msgs) == 0 {
		t.Fatalf("blocked call: msgs=%v err=%v", msgs, err)
	}
	if !msgs[0].IsError || !strings.Contains(msgs[0].Content, "blocked for this scheduled job") {
		t.Fatalf("tool message = %+v, want a clear blocked-tool error", msgs[0])
	}
	if create.calls.Load() != 0 {
		t.Fatal("the blocked tool executed")
	}

	msgs, err = exec(ctx, state, providers.ToolCall{ID: "tc-2", Name: "mcp_misa_mcp__get_order", Arguments: map[string]any{"code": "X1"}})
	if err != nil || len(msgs) == 0 || msgs[0].IsError {
		t.Fatalf("the run must continue with an allowed tool: msgs=%v err=%v", msgs, err)
	}
	if get.calls.Load() != 1 {
		t.Fatal("the allowed tool did not execute after the blocked call")
	}
}

func TestChatRun_WithoutBlockedToolsRunsEveryTool(t *testing.T) {
	create := &countingTool{name: "mcp_misa_mcp__create_order", calls: &atomic.Int32{}}
	reg := tools.NewRegistry()
	reg.Register(create)

	l := NewLoop(LoopConfig{ID: "report-agent", Tools: reg})
	req := &RunRequest{RunID: "run-1", SessionKey: "agent:report-agent:ws:direct:u1", Channel: "ws"}
	setup, err := l.injectContext(context.Background(), req)
	if err != nil {
		t.Fatalf("injectContext: %v", err)
	}
	msgs, err := l.makeExecuteToolCall(req, &runState{})(setup.ctx, &pipeline.RunState{RunID: req.RunID},
		providers.ToolCall{ID: "tc-1", Name: "mcp_misa_mcp__create_order", Arguments: map[string]any{"customer": "Customer A"}})
	if err != nil || len(msgs) == 0 || msgs[0].IsError {
		t.Fatalf("msgs=%v err=%v", msgs, err)
	}
	if create.calls.Load() != 1 {
		t.Fatal("an ordinary run must be unaffected")
	}
}

func captureWarnings(t *testing.T) *strings.Builder {
	t.Helper()
	var buf strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestChatRun_WarnsOnceWhenABlockedPatternMatchesNoTool(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(&countingTool{name: "mcp_misa_mcp__crm_sales_orders_create", calls: &atomic.Int32{}})
	logs := captureWarnings(t)

	l := NewLoop(LoopConfig{ID: "report-agent", Tools: reg})
	req := &RunRequest{
		RunID: "run-1", SessionKey: "agent:report-agent:ws:direct:u1", Channel: "ws",
		BlockedTools: []string{"mcp_misa_mcp__*create*", "mcp_misa__*create*"},
	}
	if _, err := l.injectContext(context.Background(), req); err != nil {
		t.Fatalf("injectContext: %v", err)
	}
	out := logs.String()
	if n := strings.Count(out, "cron.blocked_tools_pattern_matches_no_tool"); n != 1 {
		t.Fatalf("want one warning per run, got %d: %s", n, out)
	}
	if !strings.Contains(out, "mcp_misa__*create*") || strings.Contains(out, "patterns=\"[mcp_misa_mcp__*create*") {
		t.Fatalf("warning must name only the pattern that matches nothing: %s", out)
	}
}

func TestChatRun_NoWarningWhenEveryPatternMatches(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(&countingTool{name: "mcp_misa_mcp__crm_sales_orders_create", calls: &atomic.Int32{}})
	logs := captureWarnings(t)

	l := NewLoop(LoopConfig{ID: "report-agent", Tools: reg})
	req := &RunRequest{RunID: "run-1", SessionKey: "agent:report-agent:ws:direct:u1", Channel: "ws",
		BlockedTools: []string{"mcp_misa_mcp__*create*"}}
	if _, err := l.injectContext(context.Background(), req); err != nil {
		t.Fatalf("injectContext: %v", err)
	}
	if strings.Contains(logs.String(), "matches_no_tool") {
		t.Fatalf("unexpected warning: %s", logs.String())
	}
}
