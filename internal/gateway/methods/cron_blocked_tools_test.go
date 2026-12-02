package methods

import (
	"context"
	"reflect"
	"testing"

	"github.com/nextlevelbuilder/goclaw/pkg/protocol"
)

func TestCronCreate_BlockedToolsReachTheStore(t *testing.T) {
	svc := newStubCronStore()
	m := buildCronMethods(t, svc)
	m.handleCreate(context.Background(), nullClient(), cronReqFrame(t, protocol.MethodCronCreate, map[string]any{
		"name":         "report-job",
		"message":      "do the report",
		"schedule":     map[string]any{"kind": "every", "everyMs": 3600000},
		"blockedTools": []string{"mcp_misa_mcp__create_order", "mcp_misa_mcp__*delete*"},
	}))
	if svc.addedJob == nil {
		t.Fatal("job not created")
	}
	var got []string
	for _, p := range svc.patches {
		if p.BlockedTools != nil {
			got = *p.BlockedTools
		}
	}
	want := []string{"mcp_misa_mcp__create_order", "mcp_misa_mcp__*delete*"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blocked tools in the store patch = %v, want %v", got, want)
	}
}

func TestCronCreate_WithoutBlockedToolsLeavesFieldAlone(t *testing.T) {
	svc := newStubCronStore()
	m := buildCronMethods(t, svc)
	m.handleCreate(context.Background(), nullClient(), cronReqFrame(t, protocol.MethodCronCreate, map[string]any{
		"name":     "plain-job",
		"message":  "do it",
		"schedule": map[string]any{"kind": "every", "everyMs": 3600000},
	}))
	for _, p := range svc.patches {
		if p.BlockedTools != nil {
			t.Fatalf("patch carries blockedTools %v although the request had none", *p.BlockedTools)
		}
	}
}

func TestCronCreate_BadBlockedToolPatternIsRejectedBeforeCreate(t *testing.T) {
	svc := newStubCronStore()
	m := buildCronMethods(t, svc)
	m.handleCreate(context.Background(), nullClient(), cronReqFrame(t, protocol.MethodCronCreate, map[string]any{
		"name":         "bad-job",
		"message":      "do it",
		"schedule":     map[string]any{"kind": "every", "everyMs": 3600000},
		"blockedTools": []string{"mcp_misa_mcp__[unclosed"},
	}))
	if svc.addedJob != nil {
		t.Fatal("job created although a blocked-tool pattern is invalid")
	}
}

func TestCronUpdate_BlockedToolsPatch(t *testing.T) {
	svc := newStubCronStore()
	svc.addJob("job-1", "report-job", "")
	m := buildCronMethods(t, svc)

	m.handleUpdate(context.Background(), nullClient(), cronReqFrame(t, protocol.MethodCronUpdate, map[string]any{
		"jobId": "job-1",
		"patch": map[string]any{"blockedTools": []string{"mcp_misa_mcp__create_*"}},
	}))
	if len(svc.patches) != 1 || svc.patches[0].BlockedTools == nil ||
		!reflect.DeepEqual(*svc.patches[0].BlockedTools, []string{"mcp_misa_mcp__create_*"}) {
		t.Fatalf("patches = %+v", svc.patches)
	}

	svc.patches = nil
	m.handleUpdate(context.Background(), nullClient(), cronReqFrame(t, protocol.MethodCronUpdate, map[string]any{
		"jobId": "job-1",
		"patch": map[string]any{"blockedTools": []string{"bad[pattern"}},
	}))
	if len(svc.patches) != 0 {
		t.Fatalf("an invalid pattern reached the store: %+v", svc.patches)
	}

	svc.patches = nil
	m.handleUpdate(context.Background(), nullClient(), cronReqFrame(t, protocol.MethodCronUpdate, map[string]any{
		"jobId": "job-1",
		"patch": map[string]any{"stateless": true},
	}))
	if len(svc.patches) != 1 || svc.patches[0].BlockedTools != nil {
		t.Fatalf("a patch without blockedTools must leave it nil: %+v", svc.patches)
	}
}
