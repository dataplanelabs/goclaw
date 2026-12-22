package skills

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	guardScript = "../../docker/pip-abi-guard.sh"
	gnuTag      = "cpython-312-x86_64-linux-gnu"
	muslTag     = "cpython-312-x86_64-linux-musl"
)

func runGuard(t *testing.T, runtimeDir, tag string) string {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	cmd := exec.Command("sh", guardScript, runtimeDir)
	cmd.Env = append(os.Environ(), "GOCLAW_PY_ABI_TAG="+tag)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pip-abi-guard: %v\n%s", err, out)
	}
	return string(out)
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func entries(dir string) []string {
	var names []string
	des, _ := os.ReadDir(dir)
	for _, de := range des {
		if de.Name() != ".goclaw-abi" {
			names = append(names, de.Name())
		}
	}
	return names
}

func staleDirs(t *testing.T, runtimeDir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(runtimeDir, "pip.stale-*"))
	return m
}

// A volume that outlived an Alpine image holds *-linux-musl.so modules; on a glibc image they
// shadow the image's working copies (PIL _imaging) and every import of them fails.
func TestPipABIGuard_QuarantinesNativeModulesBuiltForAnotherLibc(t *testing.T) {
	rt := t.TempDir()
	pip := filepath.Join(rt, "pip")
	touch(t, filepath.Join(pip, "PIL", "_imaging."+muslTag+".so"))
	touch(t, filepath.Join(pip, "_cffi_backend."+gnuTag+".so"))
	touch(t, filepath.Join(pip, "reportlab", "__init__.py"))

	out := runGuard(t, rt, gnuTag)

	if exists(filepath.Join(pip, "PIL")) || exists(filepath.Join(pip, "reportlab")) {
		t.Errorf("the old packages must be gone from the live pip dir")
	}
	if !exists(pip) {
		t.Fatalf("an empty pip dir must be recreated")
	}
	if b, _ := os.ReadFile(filepath.Join(pip, ".goclaw-abi")); strings.TrimSpace(string(b)) != gnuTag {
		t.Errorf("stamp = %q, want %q", b, gnuTag)
	}
	stale := staleDirs(t, rt)
	if len(stale) != 1 {
		t.Fatalf("want one pip.stale-* dir, got %v", stale)
	}
	if !strings.Contains(filepath.Base(stale[0]), muslTag) {
		t.Errorf("stale dir %q should name the tag it was built for", filepath.Base(stale[0]))
	}
	if !exists(filepath.Join(stale[0], "PIL", "_imaging."+muslTag+".so")) {
		t.Errorf("nothing may be deleted: the old files belong in the stale dir")
	}
	if !strings.Contains(out, "quarantin") {
		t.Errorf("the move must be logged, got %q", out)
	}
}

func TestPipABIGuard_QuarantinesWhenTheStampNamesAnotherPython(t *testing.T) {
	rt := t.TempDir()
	pip := filepath.Join(rt, "pip")
	touch(t, filepath.Join(pip, "six.py"))
	if err := os.WriteFile(filepath.Join(pip, ".goclaw-abi"), []byte("cpython-311-x86_64-linux-gnu\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runGuard(t, rt, gnuTag)

	if exists(filepath.Join(pip, "six.py")) || len(staleDirs(t, rt)) != 1 {
		t.Errorf("a stamp from another python must move the dir aside")
	}
}

func TestPipABIGuard_LeavesAMatchingDirAlone(t *testing.T) {
	cases := map[string]func(pip string){
		"matching native modules, no stamp yet": func(pip string) {
			touch(t, filepath.Join(pip, "PIL", "_imaging."+gnuTag+".so"))
			touch(t, filepath.Join(pip, "six.py"))
		},
		"pure python and abi3 modules only": func(pip string) {
			touch(t, filepath.Join(pip, "six.py"))
			touch(t, filepath.Join(pip, "_rust.abi3.so"))
		},
		"matching stamp": func(pip string) {
			touch(t, filepath.Join(pip, "six.py"))
			_ = os.WriteFile(filepath.Join(pip, ".goclaw-abi"), []byte(gnuTag+"\n"), 0o644)
		},
		"empty dir": func(pip string) {},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			rt := t.TempDir()
			pip := filepath.Join(rt, "pip")
			if err := os.MkdirAll(pip, 0o755); err != nil {
				t.Fatal(err)
			}
			setup(pip)
			before := entries(pip)

			runGuard(t, rt, gnuTag)

			if len(staleDirs(t, rt)) != 0 {
				t.Errorf("nothing to quarantine, got %v", staleDirs(t, rt))
			}
			after := entries(pip)
			if strings.Join(after, ",") != strings.Join(before, ",") {
				t.Errorf("files changed: %v -> %v", before, after)
			}
			if b, _ := os.ReadFile(filepath.Join(pip, ".goclaw-abi")); strings.TrimSpace(string(b)) != gnuTag {
				t.Errorf("stamp = %q, want %q so the next start can compare", b, gnuTag)
			}
		})
	}
}

func TestPipABIGuard_NoPipDirIsANoOp(t *testing.T) {
	rt := t.TempDir()
	runGuard(t, rt, gnuTag)
	if exists(filepath.Join(rt, "pip")) {
		t.Errorf("the guard must not create the pip dir")
	}
}

// Quarantine is a one-time move: the second start finds the fresh dir stamped and leaves it.
func TestPipABIGuard_IsIdempotent(t *testing.T) {
	rt := t.TempDir()
	touch(t, filepath.Join(rt, "pip", "PIL", "_imaging."+muslTag+".so"))
	runGuard(t, rt, gnuTag)
	touch(t, filepath.Join(rt, "pip", "newpkg", "__init__.py"))
	runGuard(t, rt, gnuTag)

	if len(staleDirs(t, rt)) != 1 || !exists(filepath.Join(rt, "pip", "newpkg", "__init__.py")) {
		t.Errorf("the second run must not move anything")
	}
}

// pip/ is the app user's and the guard runs as root: a symlinked stamp is never read or written through.
func TestPipABIGuard_NeverFollowsASymlinkedStamp(t *testing.T) {
	rt := t.TempDir()
	pip := filepath.Join(rt, "pip")
	touch(t, filepath.Join(pip, "six.py"))
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("root-only-first-line\nsecond\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(pip, ".goclaw-abi")); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "planted")

	runGuard(t, rt, gnuTag)

	for _, d := range staleDirs(t, rt) {
		if strings.Contains(d, "root-only") {
			t.Errorf("a line of the symlink target reached a directory name: %s", d)
		}
	}
	if b, _ := os.ReadFile(secret); string(b) != "root-only-first-line\nsecond\n" {
		t.Errorf("the symlink target was written through: %q", b)
	}
	fi, err := os.Lstat(filepath.Join(pip, ".goclaw-abi"))
	if err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the stamp must be a regular file again, got %v %v", fi, err)
	}

	rt2 := t.TempDir()
	touch(t, filepath.Join(rt2, "pip", "six.py"))
	if err := os.Symlink(missing, filepath.Join(rt2, "pip", ".goclaw-abi")); err != nil {
		t.Fatal(err)
	}
	runGuard(t, rt2, gnuTag)
	if exists(missing) {
		t.Errorf("a dangling stamp symlink must not be created through")
	}
}

func TestPipABIGuard_NeverFollowsASymlinkedPipDir(t *testing.T) {
	rt := t.TempDir()
	target := t.TempDir()
	touch(t, filepath.Join(target, "PIL", "_imaging."+muslTag+".so"))
	if err := os.Symlink(target, filepath.Join(rt, "pip")); err != nil {
		t.Fatal(err)
	}

	runGuard(t, rt, gnuTag)

	if !exists(filepath.Join(target, "PIL", "_imaging."+muslTag+".so")) {
		t.Errorf("the symlink target must be left alone")
	}
	if fi, err := os.Lstat(filepath.Join(rt, "pip")); err != nil || !fi.IsDir() {
		t.Errorf("pip must be a real, fresh directory, got %v %v", fi, err)
	}
	if exists(filepath.Join(rt, "pip", ".goclaw-abi")) == false {
		t.Errorf("the fresh dir must be stamped")
	}
	if exists(filepath.Join(target, ".goclaw-abi")) {
		t.Errorf("the stamp was written through the symlink")
	}
}

func TestPipABIGuard_StampWithOddCharactersIsTreatedAsUnknown(t *testing.T) {
	rt := t.TempDir()
	pip := filepath.Join(rt, "pip")
	touch(t, filepath.Join(pip, "six.py"))
	if err := os.WriteFile(filepath.Join(pip, ".goclaw-abi"), []byte("x $(id) ;/..\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runGuard(t, rt, gnuTag)

	stale := staleDirs(t, rt)
	if len(stale) != 1 || !strings.Contains(filepath.Base(stale[0]), "unknown") || strings.ContainsAny(filepath.Base(stale[0]), "$();/ ") {
		t.Errorf("want one pip.stale-unknown-* dir with a clean name, got %v", stale)
	}
}

func TestPipABIGuard_StampThatIsADirectoryIsReplaced(t *testing.T) {
	rt := t.TempDir()
	touch(t, filepath.Join(rt, "pip", ".goclaw-abi", "inner"))
	runGuard(t, rt, gnuTag)
	fi, err := os.Lstat(filepath.Join(rt, "pip", ".goclaw-abi"))
	if err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the stamp must be a regular file, got %v %v", fi, err)
	}
}
