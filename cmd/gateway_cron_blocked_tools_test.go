package cmd

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/agent"
	"github.com/nextlevelbuilder/goclaw/internal/bus"
	"github.com/nextlevelbuilder/goclaw/internal/config"
	"github.com/nextlevelbuilder/goclaw/internal/scheduler"
	"github.com/nextlevelbuilder/goclaw/internal/store"
)

func cronHandlerCapturingRequest(t *testing.T, job *store.CronJob) agent.RunRequest {
	t.Helper()
	var mu sync.Mutex
	var got agent.RunRequest
	sched := scheduler.NewScheduler(nil, scheduler.DefaultQueueConfig(), func(_ context.Context, req agent.RunRequest) (*agent.RunResult, error) {
		mu.Lock()
		got = req
		mu.Unlock()
		return &agent.RunResult{Content: "ok"}, nil
	})
	defer sched.Stop()

	handler := makeCronJobHandler(sched, bus.New(), &config.Config{}, nil, nil, nil, nil)
	if _, err := handler(job); err != nil {
		t.Fatalf("cron handler: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	return got
}

func TestCronJobHandler_PassesBlockedToolsToTheRun(t *testing.T) {
	job := &store.CronJob{
		ID: "job-1", Name: "morning-report", AgentID: "report-agent", UserID: "user-1",
		Payload:      store.CronPayload{Kind: "agent_turn", Message: "make the report"},
		BlockedTools: []string{"mcp_misa_mcp__*create*", "mcp_misa_mcp__*delete*"},
	}
	req := cronHandlerCapturingRequest(t, job)
	if !reflect.DeepEqual(req.BlockedTools, job.BlockedTools) {
		t.Fatalf("run request BlockedTools = %v, want %v", req.BlockedTools, job.BlockedTools)
	}
}

func TestCronJobHandler_NoBlockedToolsMeansNone(t *testing.T) {
	job := &store.CronJob{
		ID: "job-2", Name: "plain-report", AgentID: "report-agent", UserID: "user-1",
		Payload: store.CronPayload{Kind: "agent_turn", Message: "make the report"},
	}
	if req := cronHandlerCapturingRequest(t, job); len(req.BlockedTools) != 0 {
		t.Fatalf("run request BlockedTools = %v, want none", req.BlockedTools)
	}
}
