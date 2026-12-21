package personal

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nextlevelbuilder/goclaw/internal/channels/media"
)

func TestDoDownloadNamed_ExtensionSources(t *testing.T) {
	cases := []struct {
		name     string
		urlPath  string
		nameHint string
		body     []byte
		wantExt  string
		wantMIME string
	}{
		{"url without extension, name has one", "/f/3c9a41d7e2b8", "CV.pdf", pdfBytes, ".pdf", "application/pdf"},
		{"name wins over sniffing, even when the content is odd", "/f/3c9a41d7e2b8", "Bao cao.xlsx", []byte("plain text"), ".xlsx", ""},
		{"url extension is kept and the name is not used", "/photo.jpg", "CV.pdf", pngBytes, ".jpg", ""},
		{"a caption that is not a file name is ignored, content decides", "/f/3c9a41d7e2b8", "v2.0 final", pdfBytes, ".pdf", "application/pdf"},
		{"a name with an unusable extension is ignored", "/f/3c9a41d7e2b8", "ok. thanks", pngBytes, ".png", "image/png"},
		{"unknown content stays .bin", "/f/3c9a41d7e2b8", "", []byte{0x00, 0x01, 0xff, 0xfe, 0x00}, ".bin", "application/octet-stream"},
		{"a vietnamese file name works", "/f/3c9a41d7e2b8", "13.11.2026 Công ty Ví Dụ 2020.pdf", pdfBytes, ".pdf", "application/pdf"},
		{"query string is not part of the extension", "/f/3c9a41d7e2b8?name=x.zip", "", pdfBytes, ".pdf", "application/pdf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := serveBytes(t, tc.body)
			path, err := doDownloadNamed(context.Background(), srv.URL+tc.urlPath, tc.nameHint)
			if err != nil {
				t.Fatalf("doDownloadNamed: %v", err)
			}
			t.Cleanup(func() { os.Remove(path) })
			if got := filepath.Ext(path); got != tc.wantExt {
				t.Errorf("saved as %q, want extension %s", filepath.Base(path), tc.wantExt)
			}
			if tc.wantMIME != "" {
				if got := media.DetectFileMIMEType(path); got != tc.wantMIME {
					t.Errorf("DetectFileMIMEType = %q, want %q", got, tc.wantMIME)
				}
			}
		})
	}
}

func TestExtFromAttachmentName(t *testing.T) {
	for name, want := range map[string]string{
		"CV.pdf": ".pdf", "Report.DOCX": ".docx", "a.b.xlsx": ".xlsx", "dir/x.PDF": ".pdf",
		"": "", "README": "", "v2.0": "", "ok. thanks": "", "x.toolongext": "", "x.p!f": "", "  spaced.pdf  ": ".pdf",
	} {
		if got := extFromAttachmentName(name); got != want {
			t.Errorf("extFromAttachmentName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestDoDownloadNamed_NoLeftoverBinFile(t *testing.T) {
	srv := serveBytes(t, pdfBytes)
	before, _ := filepath.Glob(filepath.Join(os.TempDir(), "goclaw_zca_*.bin"))
	path, err := doDownloadNamed(context.Background(), srv.URL+"/f/abc", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(path) })
	after, _ := filepath.Glob(filepath.Join(os.TempDir(), "goclaw_zca_*.bin"))
	if len(after) != len(before) {
		t.Errorf("renaming left a .bin behind: %d before, %d after", len(before), len(after))
	}
}
