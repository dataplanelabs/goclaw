package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The agent passes the upload's workspace path as media_id (trace 01a29910: "not found in
// conversation or uploads"). A path to a direct child of this workspace's .uploads/ is the
// same document as its name; any other path is still refused.
func TestResolveUploadedDoc_AcceptsAWorkspacePath(t *testing.T) {
	ws := t.TempDir()
	uploads := filepath.Join(ws, ".uploads")
	if err := os.MkdirAll(uploads, 0o755); err != nil {
		t.Fatal(err)
	}
	const name = "20261221-144519_s13-tai-lieu_44ce62dc.bin"
	if err := os.WriteFile(filepath.Join(uploads, name), []byte("%PDF-1.7\n1 0 obj"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(outside, []byte("%PDF-1.7\n1 0 obj"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := WithToolWorkspace(context.Background(), ws)

	for _, ok := range []string{
		filepath.Join(uploads, name),
		filepath.Join(uploads, name[:len(name)-4]),
		".uploads/" + name,
		"./.uploads/" + name,
	} {
		path, mime, found := resolveUploadedDoc(ctx, ok)
		if !found || filepath.Base(path) != name || mime != "application/pdf" {
			t.Errorf("media_id %q: found=%v path=%q mime=%q, want the upload as application/pdf", ok, found, path, mime)
		}
	}
	for _, bad := range []string{
		outside,
		filepath.Join(ws, name),
		".uploads/../" + name,
		"../" + name,
		filepath.Join(uploads, "sub", name),
		"/etc/passwd",
		".uploads/",
	} {
		if _, _, found := resolveUploadedDoc(ctx, bad); found {
			t.Errorf("media_id %q must be rejected", bad)
		}
	}
}
