package store

import (
	"fmt"
	"path"
	"strings"
)

const (
	MaxCronBlockedTools   = 100
	MaxCronBlockedToolLen = 200
)

// NormalizeBlockedTools trims, drops empties and duplicates; nil when nothing is left.
func NormalizeBlockedTools(in []string) []string {
	var out []string
	seen := make(map[string]bool, len(in))
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// ValidateBlockedTools rejects oversized lists and patterns path.Match cannot parse.
func ValidateBlockedTools(in []string) error {
	list := NormalizeBlockedTools(in)
	if len(list) > MaxCronBlockedTools {
		return fmt.Errorf("blockedTools: at most %d entries", MaxCronBlockedTools)
	}
	for _, p := range list {
		if len(p) > MaxCronBlockedToolLen {
			return fmt.Errorf("blockedTools: entry longer than %d characters", MaxCronBlockedToolLen)
		}
		if _, err := path.Match(p, ""); err != nil {
			return fmt.Errorf("blockedTools: bad pattern %q: %w", p, err)
		}
	}
	return nil
}

// MatchBlockedTool returns the first pattern (exact name or glob) that matches any of names.
func MatchBlockedTool(patterns []string, names ...string) (string, bool) {
	for _, p := range patterns {
		for _, n := range names {
			if n == "" {
				continue
			}
			if p == n {
				return p, true
			}
			if ok, err := path.Match(p, n); err == nil && ok {
				return p, true
			}
		}
	}
	return "", false
}

// UnmatchedBlockedTools returns the patterns that match none of the given tool names.
func UnmatchedBlockedTools(patterns, names []string) []string {
	var out []string
	for _, p := range patterns {
		matched := false
		for _, n := range names {
			if _, ok := MatchBlockedTool([]string{p}, n); ok {
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, p)
		}
	}
	return out
}
