package providers

import "testing"

const htmlGateway502 = "<html>\r\n<head><title>502 Bad Gateway</title></head>\r\n<body>\r\n<center><h1>502 Bad Gateway</h1></center>\r\n<hr><center>nginx</center>\r\n</body>\r\n</html>"

func TestClassifyProviderStatusTable(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantKind string
		want     FailoverReason
	}{
		{"502 HTML gateway page", 502, "zai-coding: " + htmlGateway502, "reason", FailoverServerError},
		{"502 plain", 502, "Bad Gateway", "reason", FailoverServerError},
		{"503 JSON", 503, `{"error":{"message":"service unavailable"}}`, "reason", FailoverServerError},
		{"504 HTML", 504, "<html><body><h1>504 Gateway Time-out</h1></body></html>", "reason", FailoverServerError},
		{"500 JSON", 500, `{"error":{"message":"internal error"}}`, "reason", FailoverServerError},
		{"500 empty body", 500, "", "reason", FailoverServerError},
		{"500 with overload body stays overloaded", 500, `{"error":"model is overloaded"}`, "reason", FailoverOverloaded},
		{"503 with capacity body stays overloaded", 503, "no capacity available", "reason", FailoverOverloaded},
		{"529 stays overloaded", 529, "", "reason", FailoverOverloaded},
		{"400 invalid request stays format", 400, `{"error":"invalid_request: bad tool_call"}`, "reason", FailoverFormat},
		{"400 plain is not a server error", 400, "bad request", "reason", FailoverUnknown},
		{"401 stays auth", 401, "invalid key", "reason", FailoverAuth},
		{"403 revoked stays auth permanent", 403, "key revoked", "reason", FailoverAuthPermanent},
		{"429 stays rate limit", 429, "slow down", "reason", FailoverRateLimit},
		{"404 stays model not found", 404, "model not found", "reason", FailoverModelNotFound},
		{"500 with overflow text stays context overflow", 500, "maximum context length is 1000 tokens", "context_overflow", ""},
		{"400 overflow stays context overflow", 400, "prompt is too long", "context_overflow", ""},
		{"no status, no network error", 0, "", "reason", FailoverUnknown},
	}
	c := NewDefaultClassifier()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.Classify(nil, tc.status, tc.body)
			if got.Kind != tc.wantKind || got.Reason != tc.want {
				t.Fatalf("Classify(%d) = {%s %s}, want {%s %s}", tc.status, got.Kind, got.Reason, tc.wantKind, tc.want)
			}
		})
	}
}

func TestIsRetryableErrorCoversServerErrors(t *testing.T) {
	for _, status := range []int{500, 502, 503, 504} {
		if !IsRetryableError(&HTTPError{Status: status, Body: htmlGateway502}) {
			t.Errorf("HTTP %d must stay retryable", status)
		}
	}
	for _, status := range []int{400, 401, 403, 404} {
		if IsRetryableError(&HTTPError{Status: status}) {
			t.Errorf("HTTP %d must not be retryable", status)
		}
	}
}
