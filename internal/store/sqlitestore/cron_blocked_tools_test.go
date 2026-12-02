//go:build sqlite || sqliteonly

package sqlitestore

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/nextlevelbuilder/goclaw/internal/store"
)

func TestSQLiteCronStore_BlockedToolsRoundTrip(t *testing.T) {
	cronStore, ctx, _ := newTestSQLiteCronStore(t)
	everyMS := int64(time.Hour / time.Millisecond)

	job, err := cronStore.AddJob(ctx, "report-job", store.CronSchedule{Kind: "every", EveryMS: &everyMS}, "make the report", false, "", "", "", "user-1")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}
	if job == nil {
		job = mustOnlyJob(t, cronStore, ctx)
	}
	if len(job.BlockedTools) != 0 {
		t.Fatalf("a new job must start with no blocked tools, got %v", job.BlockedTools)
	}

	blocked := []string{"mcp_misa_mcp__*create*", " mcp_misa_mcp__delete_order ", "mcp_misa_mcp__*create*", ""}
	updated, err := cronStore.UpdateJob(ctx, job.ID, store.CronJobPatch{BlockedTools: &blocked})
	if err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}
	want := []string{"mcp_misa_mcp__*create*", "mcp_misa_mcp__delete_order"}
	if !reflect.DeepEqual(updated.BlockedTools, want) {
		t.Fatalf("BlockedTools after update = %v, want %v", updated.BlockedTools, want)
	}
	if updated.Payload.BlockedTools != nil {
		t.Fatalf("the list must be exposed once, not also inside payload: %v", updated.Payload.BlockedTools)
	}
	if updated.Payload.Message != "make the report" {
		t.Fatalf("message changed: %q", updated.Payload.Message)
	}

	got, ok := cronStore.GetJob(ctx, job.ID)
	if !ok || !reflect.DeepEqual(got.BlockedTools, want) {
		t.Fatalf("GetJob BlockedTools = %v (found=%v), want %v", got, ok, want)
	}
	listed := cronStore.ListJobs(ctx, true, "", "")
	if len(listed) != 1 || !reflect.DeepEqual(listed[0].BlockedTools, want) {
		t.Fatalf("ListJobs = %+v", listed)
	}
	raw, _ := json.Marshal(listed[0])
	var asMap map[string]any
	_ = json.Unmarshal(raw, &asMap)
	if _, present := asMap["blockedTools"]; !present {
		t.Fatalf("cron.list JSON has no top-level blockedTools (gcplane compares this field): %s", raw)
	}

	newMsg := store.CronJobPatch{Message: "make the report v2"}
	afterMsg, err := cronStore.UpdateJob(ctx, job.ID, newMsg)
	if err != nil {
		t.Fatalf("UpdateJob message: %v", err)
	}
	if !reflect.DeepEqual(afterMsg.BlockedTools, want) || afterMsg.Payload.Message != "make the report v2" {
		t.Fatalf("a message-only patch must keep the list: %+v", afterMsg)
	}

	stateless := true
	afterOther, err := cronStore.UpdateJob(ctx, job.ID, store.CronJobPatch{Stateless: &stateless})
	if err != nil {
		t.Fatalf("UpdateJob stateless: %v", err)
	}
	if !reflect.DeepEqual(afterOther.BlockedTools, want) {
		t.Fatalf("a patch without blockedTools must leave it: %v", afterOther.BlockedTools)
	}

	empty := []string{}
	cleared, err := cronStore.UpdateJob(ctx, job.ID, store.CronJobPatch{BlockedTools: &empty})
	if err != nil {
		t.Fatalf("UpdateJob clear: %v", err)
	}
	if len(cleared.BlockedTools) != 0 {
		t.Fatalf("an empty list must clear the block, got %v", cleared.BlockedTools)
	}
}
