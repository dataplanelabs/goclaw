package agent

import (
	"path/filepath"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/bus"
)

// A Web Chat upload with no extension and no content type was persisted as <name>.bin with
// MimeType application/octet-stream, which read_document then sent to Gemini (400).
func TestPersistMedia_SniffsAnUnnamedUpload(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		wantMIME string
		wantExt  string
		wantKind string
	}{
		{"pdf", "%PDF-1.7\n1 0 obj\n", "application/pdf", ".pdf", "document"},
		{"unknown binary stays a .bin document", "\x00\x01\x02\xff\xfe\x00", "application/octet-stream", ".bin", "document"},
		{"plain text is not promoted", "just some words", "application/octet-stream", ".bin", "document"},
	}
	var loop Loop
	for _, c := range cases {
		for _, in := range []string{"", "application/octet-stream"} {
			t.Run(c.name+"/in="+in, func(t *testing.T) {
				ws := t.TempDir()
				src := writeTmpFile(t, "upload.bin", c.content)
				refs := loop.persistMedia("s", []bus.MediaFile{{Path: src, MimeType: in, Filename: "s13-tai-lieu"}}, ws, "")
				if len(refs) != 1 {
					t.Fatalf("got %d refs, want 1", len(refs))
				}
				if refs[0].MimeType != c.wantMIME {
					t.Errorf("mime = %q, want %q", refs[0].MimeType, c.wantMIME)
				}
				if got := filepath.Ext(refs[0].Path); got != c.wantExt {
					t.Errorf("saved as %q, want extension %s", filepath.Base(refs[0].Path), c.wantExt)
				}
				if refs[0].Kind != c.wantKind {
					t.Errorf("kind = %q, want %q", refs[0].Kind, c.wantKind)
				}
			})
		}
	}
}
