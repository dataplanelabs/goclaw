// Package secretenv decides which inherited environment variables are gateway secrets,
// so every child-process path (host exec, ACP, Claude CLI) applies the same rule.
package secretenv

import "strings"

var (
	serverPrefixes = []string{"GOCLAW_", "SEAWEEDFS_"}
	serverContains = []string{"POSTGRES", "DSN"}
	serverExact    = []string{"PGPASSWORD", "PGPASSFILE"}
	credSuffixes   = []string{"_PASSWORD", "_SECRET", "_TOKEN", "_API_KEY", "_SECRET_KEY", "_ACCESS_KEY"}
)

// IsServerKey reports whether an env name belongs to the gateway deployment itself
// (its own config, database and object store). Case-insensitive: a lower-case copy is still a secret.
func IsServerKey(key string) bool {
	k := strings.ToUpper(key)
	for _, p := range serverPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	for _, c := range serverContains {
		if strings.Contains(k, c) {
			return true
		}
	}
	for _, e := range serverExact {
		if k == e {
			return true
		}
	}
	return false
}

// IsCredentialLikeKey reports whether an env name looks like a credential by its suffix
// (_TOKEN, _PASSWORD, _API_KEY, ...). It is broader than IsServerKey: a child that legitimately
// needs a provider key of its own (the Claude CLI) must not use it.
func IsCredentialLikeKey(key string) bool {
	k := strings.ToUpper(key)
	for _, s := range credSuffixes {
		if strings.HasSuffix(k, s) {
			return true
		}
	}
	return false
}

// IsSecretKey is IsServerKey or IsCredentialLikeKey: the rule for children that run model-chosen commands.
func IsSecretKey(key string) bool { return IsServerKey(key) || IsCredentialLikeKey(key) }
