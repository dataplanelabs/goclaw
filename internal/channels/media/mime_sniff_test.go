package media

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func writeTemp(t *testing.T, name string, body []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func zipBytes(t *testing.T, names ...string) []byte {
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

func TestSniffMIMEType(t *testing.T) {
	cases := []struct {
		name string
		body []byte
		want string
	}{
		{"pdf", []byte("%PDF-1.7\n1 0 obj"), "application/pdf"},
		{"png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "image/png"},
		{"jpeg", []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"), "image/jpeg"},
		{"gif", []byte("GIF89a\x01\x00\x01\x00"), "image/gif"},
		{"docx", zipBytes(t, "[Content_Types].xml", "word/document.xml"), mimeDOCX},
		{"xlsx", zipBytes(t, "[Content_Types].xml", "xl/workbook.xml"), mimeXLSX},
		{"pptx", zipBytes(t, "[Content_Types].xml", "ppt/presentation.xml"), mimePPTX},
		{"plain zip", zipBytes(t, "a.txt", "b.txt"), "application/zip"},
		{"text without a charset suffix", []byte("a,b\n1,2\n"), "text/plain"},
		{"unknown binary", []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x00}, octetStream},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SniffMIMEType(writeTemp(t, "token.bin", tc.body)); got != tc.want {
				t.Errorf("SniffMIMEType = %q, want %q", got, tc.want)
			}
		})
	}
	if got := SniffMIMEType(filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Errorf("SniffMIMEType(missing) = %q, want empty", got)
	}
}

func TestDetectFileMIMEType(t *testing.T) {
	pdf := []byte("%PDF-1.7\n1 0 obj")
	cases := []struct {
		name string
		file string
		body []byte
		want string
	}{
		{"a known extension is not second-guessed", "notes.csv", pdf, DetectMIMEType("notes.csv")},
		{"a pdf name stays a pdf", "cv.pdf", pdf, "application/pdf"},
		{"no extension: content decides", "token", pdf, "application/pdf"},
		{".bin: content decides", "x.bin", pdf, "application/pdf"},
		{"unknown extension: content decides", "x.zzz", pdf, "application/pdf"},
		{"nothing to go on", "x.bin", []byte{0x00, 0xff, 0x00}, octetStream},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectFileMIMEType(writeTemp(t, tc.file, tc.body))
			if got != tc.want {
				t.Errorf("DetectFileMIMEType = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExtForSniffedMIME(t *testing.T) {
	for mime, want := range map[string]string{
		"application/pdf": ".pdf", mimeDOCX: ".docx", mimeXLSX: ".xlsx", "image/png": ".png",
		"text/plain": ".txt", octetStream: "", "text/html": "",
	} {
		if got := ExtForSniffedMIME(mime); got != want {
			t.Errorf("ExtForSniffedMIME(%q) = %q, want %q", mime, got, want)
		}
	}
}
