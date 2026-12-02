package tools

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/nextlevelbuilder/goclaw/internal/store"
)

const ctxBlockedTools toolContextKey = "tool_blocked_tools"

// WithBlockedTools makes the registry refuse tools matching these names or globs
// for every call made with the returned context (one cron run).
func WithBlockedTools(ctx context.Context, patterns []string) context.Context {
	if len(patterns) == 0 {
		return ctx
	}
	return context.WithValue(ctx, ctxBlockedTools, patterns)
}

func BlockedToolsFromCtx(ctx context.Context) []string {
	v, _ := ctx.Value(ctxBlockedTools).([]string)
	return v
}

func blockedToolResult(ctx context.Context, requested, canonical string) *Result {
	patterns := BlockedToolsFromCtx(ctx)
	if len(patterns) == 0 {
		return nil
	}
	pattern, ok := store.MatchBlockedTool(patterns, requested, canonical)
	if !ok {
		return nil
	}
	slog.Warn("security.cron_tool_blocked", "tool", canonical, "pattern", pattern)
	return ErrorResult(fmt.Sprintf(
		"Tool %q is blocked for this scheduled job. Do not retry it or look for a workaround; report what you have and finish the run without it.",
		canonical))
}
