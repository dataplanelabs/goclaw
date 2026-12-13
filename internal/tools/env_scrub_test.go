package tools

import (
	"context"
	"strings"
	"testing"
)

func envContains(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

func TestScrubCredentialEnv_StripsStatic(t *testing.T) {
	in := []string{
		"HOME=/root",
		"GH_TOKEN=secret-abc",
		"PATH=/usr/bin",
		"AWS_SECRET_ACCESS_KEY=topsecret",
	}
	out := scrubCredentialEnv(in, nil)

	if envContains(out, "GH_TOKEN") {
		t.Fatalf("GH_TOKEN must be scrubbed, got: %v", out)
	}
	if envContains(out, "AWS_SECRET_ACCESS_KEY") {
		t.Fatalf("AWS_SECRET_ACCESS_KEY must be scrubbed, got: %v", out)
	}
	if !envContains(out, "HOME") || !envContains(out, "PATH") {
		t.Fatalf("essential vars must be preserved, got: %v", out)
	}
}

func TestScrubCredentialEnv_StripsDynamic(t *testing.T) {
	in := []string{
		"HOME=/root",
		"MY_CUSTOM_SECRET=hello",
		"KEEP_ME=yes",
	}
	out := scrubCredentialEnv(in, []string{"MY_CUSTOM_SECRET"})

	if envContains(out, "MY_CUSTOM_SECRET") {
		t.Fatalf("MY_CUSTOM_SECRET must be scrubbed, got: %v", out)
	}
	if !envContains(out, "KEEP_ME") {
		t.Fatalf("KEEP_ME must be preserved, got: %v", out)
	}
}

func TestScrubCredentialEnv_PreservesEssentials(t *testing.T) {
	in := []string{
		"HOME=/root",
		"PATH=/usr/bin",
		"TERM=xterm",
		"LANG=en_US.UTF-8",
		"USER=alice",
		"TZ=UTC",
	}
	out := scrubCredentialEnv(in, nil)
	for _, k := range []string{"HOME", "PATH", "TERM", "LANG", "USER", "TZ"} {
		if !envContains(out, k) {
			t.Fatalf("expected %s preserved, got: %v", k, out)
		}
	}
}

func TestScrubCredentialEnv_PreservesUnrelated(t *testing.T) {
	in := []string{
		"FOO=bar",
		"RANDOM_APP_FLAG=1",
		"NPM_TOKEN=leakme", // static deny-list → should be scrubbed
	}
	out := scrubCredentialEnv(in, nil)
	if !envContains(out, "FOO") {
		t.Fatalf("FOO must be preserved, got: %v", out)
	}
	if !envContains(out, "RANDOM_APP_FLAG") {
		t.Fatalf("RANDOM_APP_FLAG must be preserved, got: %v", out)
	}
	if envContains(out, "NPM_TOKEN") {
		t.Fatalf("NPM_TOKEN must be scrubbed (static), got: %v", out)
	}
}

// Basic smoke for the JSON key extractor used to feed dynamic keys.
func TestExtractJSONTopKeys_Simple(t *testing.T) {
	keys := extractJSONTopKeys([]byte(`{"GH_TOKEN":"x","GH_CONFIG_DIR":"/tmp"}`))
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys, got %d: %v", len(keys), keys)
	}
	want := map[string]bool{"GH_TOKEN": true, "GH_CONFIG_DIR": true}
	for _, k := range keys {
		if !want[k] {
			t.Fatalf("unexpected key %q", k)
		}
	}
}

func TestExtractJSONTopKeys_NestedIgnored(t *testing.T) {
	keys := extractJSONTopKeys([]byte(`{"A":{"nested":"v"},"B":"x"}`))
	if len(keys) != 2 {
		t.Fatalf("expected 2 top keys, got %d: %v", len(keys), keys)
	}
}

func TestExtractJSONTopKeys_Malformed(t *testing.T) {
	if keys := extractJSONTopKeys([]byte(`not json`)); keys != nil {
		t.Fatalf("expected nil on malformed input, got %v", keys)
	}
}

// A fall-through exec child must not see gateway secrets or connection strings, whatever their name,
// and must keep what a command needs to run. Names are synthetic copies of the real deployment's.
func TestScrubCredentialEnv_DropsServerSecretsByPattern(t *testing.T) {
	secrets := []string{
		"GOCLAW_GATEWAY_TOKEN", "GOCLAW_ENCRYPTION_KEY", "GOCLAW_POSTGRES_DSN", "GOCLAW_CONFIG", "GOCLAW_OWNER_IDS",
		"POSTGRES_PASSWORD", "SEAWEEDFS_S3_ACCESS_KEY", "SEAWEEDFS_S3_SECRET_KEY", "SEAWEEDFS_S3_ENDPOINT",
		"DATABASE_DSN", "REPORTS_DSN", "PGPASSWORD", "NEW_SERVICE_API_KEY", "SOME_APP_TOKEN", "goclaw_gateway_token",
	}
	essentials := []string{
		"PATH", "HOME", "LANG", "TZ", "USER", "PWD", "TMPDIR", "PYTHONPATH", "NODE_PATH", "NPM_CONFIG_PREFIX",
		"PIP_CACHE_DIR", "HTTPS_PROXY", "SSL_CERT_FILE", "GPG_KEY", "KUBERNETES_SERVICE_HOST", "VIENEU_MODE",
	}
	var in []string
	for _, k := range secrets {
		in = append(in, k+"=synthetic-value")
	}
	for _, k := range essentials {
		in = append(in, k+"=ok")
	}
	out := scrubCredentialEnv(in, nil)
	for _, k := range secrets {
		if envContains(out, k) {
			t.Errorf("%s must not reach an exec child", k)
		}
	}
	for _, k := range essentials {
		if !envContains(out, k) {
			t.Errorf("%s must still reach an exec child", k)
		}
	}
}

// The deny-list path stays: a tool-registered credential key is still dropped, a malformed entry is kept as before.
func TestScrubCredentialEnv_DynamicAndMalformedUnchanged(t *testing.T) {
	out := scrubCredentialEnv([]string{"MY_CUSTOM_SECRET_X=1", "KEEP=1", "NOEQUALS"}, []string{"MY_CUSTOM_SECRET_X"})
	if envContains(out, "MY_CUSTOM_SECRET_X") || !envContains(out, "KEEP") || len(out) != 2 {
		t.Fatalf("unexpected env: %v", out)
	}
}

// The real path: sh -c env in a gateway process that holds the secrets.
func TestExecHost_ChildDoesNotInheritServerSecrets(t *testing.T) {
	t.Setenv("GOCLAW_GATEWAY_TOKEN", "synthetic-gateway-token")
	t.Setenv("GOCLAW_POSTGRES_DSN", "postgres://synthetic:synthetic@db/synthetic")
	t.Setenv("POSTGRES_PASSWORD", "synthetic-pg")
	t.Setenv("SEAWEEDFS_S3_SECRET_KEY", "synthetic-s3")
	tool := NewExecTool(t.TempDir(), false)
	res := tool.executeOnHost(context.Background(), "env", t.TempDir())
	if res.IsError {
		t.Fatalf("exec failed: %s", res.ForLLM)
	}
	for _, leak := range []string{"synthetic-gateway-token", "synthetic-gateway", "synthetic-pg", "synthetic-s3", "GOCLAW_", "POSTGRES", "SEAWEEDFS_"} {
		if strings.Contains(res.ForLLM, leak) {
			t.Errorf("child env contains %q:\n%s", leak, res.ForLLM)
		}
	}
	if !strings.Contains(res.ForLLM, "PATH=") {
		t.Errorf("PATH must still be set:\n%s", res.ForLLM)
	}
}
