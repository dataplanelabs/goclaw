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
	if err := ValidateBlockedTools([]string{"mcp_example__*create*", "exact_tool"}); err != nil {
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
	patterns := []string{"mcp_example__*create*", "exact_tool", "mcp_example__update_?"}
	cases := []struct {
		names []string
		want  string
		ok    bool
	}{
		{[]string{"mcp_example__create_order"}, "mcp_example__*create*", true},
		{[]string{"mcp_example__bulk_create"}, "mcp_example__*create*", true},
		{[]string{"exact_tool"}, "exact_tool", true},
		{[]string{"exact_tool_2"}, "", false},
		{[]string{"mcp_example__update_a"}, "mcp_example__update_?", true},
		{[]string{"mcp_example__update_ab"}, "", false},
		{[]string{"mcp_example__get_order"}, "", false},
		{[]string{"alias_name", "mcp_example__create_order"}, "mcp_example__*create*", true},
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
