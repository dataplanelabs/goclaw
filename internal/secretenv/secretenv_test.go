package secretenv

import "testing"

func TestKeys(t *testing.T) {
	server := []string{"GOCLAW_GATEWAY_TOKEN", "goclaw_config", "POSTGRES_PASSWORD", "DATABASE_DSN", "REPORTS_DSN", "SEAWEEDFS_S3_ENDPOINT", "PGPASSWORD"}
	credOnly := []string{"NEW_SERVICE_API_KEY", "SOME_APP_TOKEN", "DB_PASSWORD", "X_SECRET", "S3_ACCESS_KEY", "APP_SECRET_KEY"}
	plain := []string{"PATH", "HOME", "LANG", "TZ", "PYTHONPATH", "NODE_PATH", "HTTPS_PROXY", "GPG_KEY", "KUBERNETES_SERVICE_HOST", "CLAUDE_CODE_EFFORT_LEVEL"}
	for _, k := range server {
		if !IsServerKey(k) || !IsSecretKey(k) {
			t.Errorf("%s must be a server key", k)
		}
	}
	for _, k := range credOnly {
		if IsServerKey(k) || !IsCredentialLikeKey(k) || !IsSecretKey(k) {
			t.Errorf("%s must be credential-like only", k)
		}
	}
	for _, k := range plain {
		if IsSecretKey(k) {
			t.Errorf("%s must pass", k)
		}
	}
}
