package store

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeBlockedTools(t *testing.T) {
	got := NormalizeBlockedTools([]string{" a ", "", "a", "b*", "  "})
	if !reflect.DeepEqual(got, []string{"a", "b*"}) {
		t.Fatalf("got %v", got)
	}
	if NormalizeBlockedTools([]string{"", " "}) != nil || NormalizeBlockedTools(nil) != nil {
		t.Fatal("an empty list must normalize to nil so the payload key is omitted")
	}
}

func TestValidateBlockedTools(t *testing.T) {
	if err := ValidateBlockedTools([]string{"mcp_misa_mcp__*create*", "exact_tool"}); err != nil {
		t.Fatalf("valid list rejected: %v", err)
	}
	if err := ValidateBlockedTools(nil); err != nil {
		t.Fatalf("empty list rejected: %v", err)
	}
	if err := ValidateBlockedTools([]string{"bad[pattern"}); err == nil {
		t.Fatal("unclosed bracket accepted")
	}
	if err := ValidateBlockedTools([]string{strings.Repeat("x", MaxCronBlockedToolLen+1)}); err == nil {
		t.Fatal("over-long entry accepted")
	}
	many := make([]string, MaxCronBlockedTools+1)
	for i := range many {
		many[i] = "tool_" + strings.Repeat("a", i%5) + string(rune('a'+i%26)) + strings.Repeat("b", i/26)
	}
	if err := ValidateBlockedTools(many); err == nil {
		t.Fatal("too many entries accepted")
	}
}

func TestMatchBlockedTool(t *testing.T) {
	patterns := []string{"mcp_misa_mcp__*create*", "exact_tool", "mcp_misa_mcp__update_?"}
	cases := []struct {
		names []string
		want  string
		ok    bool
	}{
		{[]string{"mcp_misa_mcp__create_order"}, "mcp_misa_mcp__*create*", true},
		{[]string{"mcp_misa_mcp__bulk_create"}, "mcp_misa_mcp__*create*", true},
		{[]string{"exact_tool"}, "exact_tool", true},
		{[]string{"exact_tool_2"}, "", false},
		{[]string{"mcp_misa_mcp__update_a"}, "mcp_misa_mcp__update_?", true},
		{[]string{"mcp_misa_mcp__update_ab"}, "", false},
		{[]string{"mcp_misa_mcp__get_order"}, "", false},
		{[]string{"alias_name", "mcp_misa_mcp__create_order"}, "mcp_misa_mcp__*create*", true},
		{[]string{""}, "", false},
	}
	for _, tc := range cases {
		got, ok := MatchBlockedTool(patterns, tc.names...)
		if got != tc.want || ok != tc.ok {
			t.Errorf("MatchBlockedTool(%v) = %q,%v want %q,%v", tc.names, got, ok, tc.want, tc.ok)
		}
	}
	if _, ok := MatchBlockedTool(nil, "anything"); ok {
		t.Fatal("no patterns must block nothing")
	}
}

func TestUnmatchedBlockedTools(t *testing.T) {
	names := []string{"mcp_misa_mcp__crm_sales_orders_create", "mcp_misa_mcp__crm_query", "create_order"}
	got := UnmatchedBlockedTools([]string{"mcp_misa_mcp__*create*", "mcp_misa__*create*", "create_order", "nothing_*"}, names)
	want := []string{"mcp_misa__*create*", "nothing_*"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := UnmatchedBlockedTools(nil, names); got != nil {
		t.Fatalf("no patterns: got %v", got)
	}
}
