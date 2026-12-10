package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/store"
)

type recordingCronStore struct {
	store.CronStore
	patches []store.CronJobPatch
	added   int
}

func (s *recordingCronStore) GetJob(_ context.Context, id string) (*store.CronJob, bool) {
	return &store.CronJob{ID: id, Name: "report", BlockedTools: []string{"mcp_misa_mcp__*create*"}}, true
}

func (s *recordingCronStore) UpdateJob(_ context.Context, id string, p store.CronJobPatch) (*store.CronJob, error) {
	s.patches = append(s.patches, p)
	return &store.CronJob{ID: id, Name: "report"}, nil
}

func (s *recordingCronStore) AddJob(_ context.Context, name string, _ store.CronSchedule, _ string, _ bool, _, _, _, _ string) (*store.CronJob, error) {
	s.added++
	return &store.CronJob{ID: "new", Name: name}, nil
}

func TestCronTool_UpdateCannotTouchBlockedTools(t *testing.T) {
	blocked := WithBlockedTools(context.Background(), []string{"mcp_misa_mcp__*create*"})
	for _, key := range []string{"blockedTools", "blockedtools", "BLOCKEDTOOLS"} {
		st := &recordingCronStore{}
		tool := NewCronTool(st)
		for _, val := range []any{[]any{}, []any{"mcp_misa_mcp__*"}, nil} {
			res := tool.handleUpdate(blocked, map[string]any{"jobId": "j1", "patch": map[string]any{key: val}}, "", "")
			if !res.IsError || !strings.Contains(res.ForLLM, "blockedTools cannot be set") {
				t.Fatalf("key %q value %v: want refusal, got %+v", key, val, res)
			}
		}
		if len(st.patches) != 0 {
			t.Fatalf("key %q: the store was updated: %+v", key, st.patches)
		}
	}
}

func TestCronTool_UpdateRefusesBlockedToolsEvenWithOtherFields(t *testing.T) {
	st := &recordingCronStore{}
	res := NewCronTool(st).handleUpdate(context.Background(),
		map[string]any{"jobId": "j1", "patch": map[string]any{"enabled": false, "blockedTools": []any{}}}, "", "")
	if !res.IsError || len(st.patches) != 0 {
		t.Fatalf("the whole update must be refused, nothing half applied: %+v patches=%d", res, len(st.patches))
	}
}

func TestCronTool_OtherPatchFieldsStillWork(t *testing.T) {
	st := &recordingCronStore{}
	blocked := WithBlockedTools(context.Background(), []string{"mcp_misa_mcp__*create*"})
	res := NewCronTool(st).handleUpdate(blocked,
		map[string]any{"jobId": "j1", "patch": map[string]any{"enabled": false, "stateless": true}}, "", "")
	if res.IsError {
		t.Fatalf("update failed: %s", res.ForLLM)
	}
	if len(st.patches) != 1 {
		t.Fatalf("want one UpdateJob call, got %d", len(st.patches))
	}
	p := st.patches[0]
	if p.Enabled == nil || *p.Enabled != false || p.Stateless == nil || *p.Stateless != true {
		t.Fatalf("patch fields lost: %+v", p)
	}
	if p.BlockedTools != nil {
		t.Fatalf("BlockedTools must stay nil (unchanged), got %v", *p.BlockedTools)
	}
}

func TestCronTool_AddCannotSetBlockedTools(t *testing.T) {
	st := &recordingCronStore{}
	res := NewCronTool(st).handleAdd(context.Background(), map[string]any{"job": map[string]any{
		"name": "x", "message": "m", "blockedTools": []any{"a"},
		"schedule": map[string]any{"kind": "every", "everyMs": float64(60000)},
	}}, "agent", "user")
	if !res.IsError || st.added != 0 {
		t.Fatalf("add must be refused: %+v added=%d", res, st.added)
	}
}
