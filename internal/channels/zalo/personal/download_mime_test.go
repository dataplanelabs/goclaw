package personal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/channels/media"
)

var (
	pdfBytes = []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")
)

func serveBytes(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A Zalo file URL carries no extension (a token path), so the saved file used to be
// goclaw_zca_*.bin and its MIME application/octet-stream; read_document then failed.
func TestDoDownload_ExtensionlessURLKeepsTheRealFileType(t *testing.T) {
	cases := []struct {
		name    string
		body    []byte
		wantExt string
		wantMIM string
	}{
		{"pdf", pdfBytes, ".pdf", "application/pdf"},
		{"png", pngBytes, ".png", "image/png"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := serveBytes(t, tc.body)
			path, err := doDownload(context.Background(), srv.URL+"/file/3c9a41d7e2b84f10")
			if err != nil {
				t.Fatalf("doDownload: %v", err)
			}
			t.Cleanup(func() { os.Remove(path) })
			if got := filepath.Ext(path); got != tc.wantExt {
				t.Errorf("saved as %q, want extension %s", filepath.Base(path), tc.wantExt)
			}
			if got := media.DetectMIMEType(path); got != tc.wantMIM {
				t.Errorf("DetectMIMEType(%q) = %q, want %q", filepath.Base(path), got, tc.wantMIM)
			}
		})
	}
}
