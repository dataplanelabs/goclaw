package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/providers"
)

func zipWith(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("<x/>"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A document ref persisted as .uploads/<name>.bin with MimeType application/octet-stream
// (a Zalo file with no extension in its URL) must still reach the provider with its real type:
// Gemini rejects application/octet-stream (trace 01a2939d, read_document media_id=null).
func TestResolveDocumentFile_SniffsAnOctetStreamRef(t *testing.T) {
	cases := []struct {
		name string
		body []byte
		want string
	}{
		{"pdf", []byte("%PDF-1.7\n1 0 obj\n"), "application/pdf"},
		{"docx", zipWith(t, "[Content_Types].xml", "word/document.xml"), "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		{"xlsx", zipWith(t, "[Content_Types].xml", "xl/workbook.xml"), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
		{"png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "image/png"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			p := filepath.Join(ws, ".uploads", "20261220-132148_sender_doc_0405635d.bin")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, tc.body, 0o644); err != nil {
				t.Fatal(err)
			}
			ctx := WithMediaDocRefs(context.Background(), []providers.MediaRef{
				{ID: "doc-1", Kind: "document", MimeType: "application/octet-stream", Path: p},
			})
			path, mime, err := (&ReadDocumentTool{}).resolveDocumentFile(ctx, "")
			if err != nil {
				t.Fatalf("resolveDocumentFile: %v", err)
			}
			if path != p {
				t.Errorf("path = %q, want %q", path, p)
			}
			if mime != tc.want {
				t.Errorf("mime = %q, want %q", mime, tc.want)
			}
		})
	}
}

// A ref whose stored type is already right is used as is, with no sniffing.
func TestResolveDocumentFile_KeepsAKnownRefMIME(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "report.pdf")
	if err := os.WriteFile(p, []byte("not really a pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := WithMediaDocRefs(context.Background(), []providers.MediaRef{
		{ID: "doc-1", Kind: "document", MimeType: "application/pdf", Path: p},
	})
	_, mime, err := (&ReadDocumentTool{}).resolveDocumentFile(ctx, "doc-1")
	if err != nil || mime != "application/pdf" {
		t.Fatalf("mime = %q, err = %v, want application/pdf", mime, err)
	}
}

// Unknown binary content stays octet-stream: nothing is invented.
func TestResolveDocumentFile_UnknownContentStaysOctetStream(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "blob.bin")
	if err := os.WriteFile(p, []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x00, 0x03}, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := WithMediaDocRefs(context.Background(), []providers.MediaRef{
		{ID: "doc-1", Kind: "document", MimeType: "application/octet-stream", Path: p},
	})
	_, mime, err := (&ReadDocumentTool{}).resolveDocumentFile(ctx, "")
	if err != nil || mime != "application/octet-stream" {
		t.Fatalf("mime = %q, err = %v, want application/octet-stream", mime, err)
	}
}
