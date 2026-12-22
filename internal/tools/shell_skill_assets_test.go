package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/nextlevelbuilder/goclaw/internal/store"
)

// gatewayExecTool mirrors the exec wiring in cmd/gateway_setup.go.
func gatewayExecTool(t *testing.T) (*ExecTool, string, string) {
	t.Helper()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	workspaceRoot := filepath.Join(root, "workspace")
	workspace := filepath.Join(workspaceRoot, "tenants", "tenant-a", "chat-1")
	tool := NewExecTool(workspaceRoot, true)
	tool.DenyPaths(dataDir, ".goclaw/")
	tool.AllowPathExemptions(
		".goclaw/skills-store/",
		filepath.Join(dataDir, "skills-store")+"/",
	)
	tool.SetSkillsDataDir(dataDir)
	return tool, dataDir, workspace
}

func execDenied(t *testing.T, tool *ExecTool, workspace, command string) bool {
	t.Helper()
	ctx := WithToolWorkspace(context.Background(), workspace)
	res := tool.Execute(ctx, map[string]any{"command": command})
	return res.IsError && strings.Contains(res.ForLLM, "command denied by safety policy")
}

// The agent runs the same python body twice; the asset path is the same skill file. One run was
// denied by the /app/data pattern and one was not (trace 01a29790), so the verdict must not
// depend on how the command is spelled.
func TestExecSkillAssetPath_VerdictDoesNotDependOnSpelling(t *testing.T) {
	tool, dataDir, workspace := gatewayExecTool(t)
	logo := filepath.Join(dataDir, "tenants", "tenant-a", "skills-store", "report-demo", "1", "assets", "logo.jpg")

	spellings := map[string]string{
		"assignment inside a heredoc body": "mkdir -p generated/offer && python3 - <<'PY'\nlogo='" + logo + "'\nprint(logo)\nPY",
		"call argument inside a heredoc":   "/usr/bin/python3 - <<'PY'\nprint(open('" + logo + "', 'rb').read(1))\nPY",
		"plain argument":                   "ls -l " + logo,
		"double-quoted call":               "python3 - <<'PY'\nprint(len(\"" + logo + "\"))\nPY",
	}
	verdicts := map[string]bool{}
	for name, cmd := range spellings {
		verdicts[name] = execDenied(t, tool, workspace, cmd)
	}
	first := verdicts["plain argument"]
	for name, denied := range verdicts {
		if denied != first {
			t.Errorf("%s: denied=%v, but a plain argument naming the same file is denied=%v", name, denied, first)
		}
	}
}

// A skill's own assets are readable by exec of the same tenant; nothing else under the data dir is.
func TestExecDataDir_OnlyTheTenantsSkillAssetsAreReadable(t *testing.T) {
	tool, dataDir, workspace := gatewayExecTool(t)
	assets := filepath.Join(dataDir, "tenants", "tenant-a", "skills-store", "report-demo", "1", "assets", "logo.jpg")

	if execDenied(t, tool, workspace, "ls -l "+assets) {
		t.Errorf("own skill asset must be readable")
	}
	for name, p := range map[string]string{
		"other tenant skill asset": filepath.Join(dataDir, "tenants", "tenant-b", "skills-store", "report-demo", "1", "assets", "logo.jpg"),
		"other tenant workspace":   filepath.Join(dataDir, "tenants", "tenant-b", "workspace", "notes.txt"),
		"own tenant non-skill":     filepath.Join(dataDir, "tenants", "tenant-a", "secrets.json"),
		"runtime pip":              filepath.Join(dataDir, ".runtime", "pip", "x.py"),
		"database file":            filepath.Join(dataDir, "goclaw.db"),
		"config":                   filepath.Join(dataDir, "config.json"),
		"traversal out of assets":  assets + "/../../../../../goclaw.db",
	} {
		if !execDenied(t, tool, workspace, "cat "+p) {
			t.Errorf("%s must stay denied: cat %s", name, p)
		}
		if !execDenied(t, tool, workspace, "python3 - <<'PY'\nprint(open('"+p+"').read())\nPY") {
			t.Errorf("%s must stay denied inside a heredoc", name)
		}
	}
}

// One word naming an allowed asset and a protected file is still denied.
func TestExecDataDir_AllowedPathDoesNotShieldAProtectedOneInTheSameWord(t *testing.T) {
	tool, dataDir, workspace := gatewayExecTool(t)
	own := filepath.Join(dataDir, "tenants", "tenant-a", "skills-store", "report-demo", "1", "assets", "logo.jpg")
	cmd := "python3 - <<'PY'\nprint(open('" + own + "'), open('" + filepath.Join(dataDir, "goclaw.db") + "'))\nPY"
	if !execDenied(t, tool, workspace, cmd) {
		t.Errorf("a protected path next to an allowed one must still be denied")
	}
}

// A channel run carries the tenant slug in ctx or only a workspace under tenants/<segment>;
// a run with neither gets no tenant skills-store at all.
func TestExecDataDir_TenantComesFromCtxOrWorkspace(t *testing.T) {
	tool, dataDir, workspace := gatewayExecTool(t)
	assetOf := func(tenant string) string {
		return filepath.Join(dataDir, "tenants", tenant, "skills-store", "s", "1", "assets", "a.png")
	}

	slugCtx := store.WithTenantSlug(WithToolWorkspace(context.Background(), filepath.Join(t.TempDir(), "elsewhere")), "tenant-b")
	if res := tool.Execute(slugCtx, map[string]any{"command": "ls " + assetOf("tenant-b")}); strings.Contains(res.ForLLM, "denied by safety policy") {
		t.Errorf("slug in ctx: own skills-store must be readable: %s", res.ForLLM)
	}
	if res := tool.Execute(slugCtx, map[string]any{"command": "ls " + assetOf("tenant-a")}); !strings.Contains(res.ForLLM, "denied by safety policy") {
		t.Errorf("slug in ctx: another tenant's skills-store must be denied")
	}

	if execDenied(t, tool, workspace, "ls "+assetOf("tenant-a")) {
		t.Errorf("workspace under tenants/tenant-a: own skills-store must be readable")
	}
	if !execDenied(t, tool, workspace, "ls "+assetOf("tenant-b")) {
		t.Errorf("workspace under tenants/tenant-a: tenant-b skills-store must be denied")
	}

	bare := WithToolWorkspace(context.Background(), t.TempDir())
	if res := tool.Execute(bare, map[string]any{"command": "ls " + assetOf("tenant-a")}); !strings.Contains(res.ForLLM, "denied by safety policy") {
		t.Errorf("no tenant in ctx or workspace: tenant skills-store must be denied")
	}

	hostile := store.WithTenantSlug(bare, "../..")
	if res := tool.Execute(hostile, map[string]any{"command": "ls " + filepath.Join(dataDir, "goclaw.db")}); !strings.Contains(res.ForLLM, "denied by safety policy") {
		t.Errorf("a traversal slug must not widen the exemption")
	}
}

// A path built from an allowed prefix must not climb out of it; the deny is a literal-text check, not a sandbox.
func TestExecDataDir_TraversalAfterAnAllowedPrefixIsDenied(t *testing.T) {
	tool, dataDir, workspace := gatewayExecTool(t)
	own := filepath.Join(dataDir, "tenants", "tenant-a", "skills-store", "report-demo")
	for name, cmd := range map[string]string{
		"parameter expansion before dotdot":  "cat " + own + "${x}/../../../../config.json",
		"command substitution before dotdot": "cat " + own + "$(true)/../../../../config.json",
		"python string concatenation":        "python3 - <<'PY'\nprint(open('" + own + "' + '/../../../../config.json').read())\nPY",
		"python concat reaching a tenant":    "python3 - <<'PY'\nprint(open('" + own + "' + '/../../../tenant-b/skills-store/s/secret.txt').read())\nPY",
		"backtick before dotdot":             "cat " + own + "`true`/../../../../config.json",
	} {
		if !execDenied(t, tool, workspace, cmd) {
			t.Errorf("%s must be denied", name)
		}
	}
	if execDenied(t, tool, workspace, "cat "+own+"/1/assets/logo.jpg") {
		t.Errorf("a plain own skill asset must stay readable")
	}
}

// Team runs live under <dataDir>/tenants/<slug|uuid>/teams, cron and DM runs under <workspace>/tenants/<slug>; each keeps its own skills-store.
func TestExecDataDir_EveryRunKindKeepsItsOwnSkillsStore(t *testing.T) {
	tool, dataDir, _ := gatewayExecTool(t)
	root := filepath.Dir(dataDir)
	skill := func(tenant string) string {
		return filepath.Join(dataDir, "tenants", tenant, "skills-store", "sales-of-day", "7", "scripts", "format_report.py")
	}
	cases := map[string]struct {
		ctx    context.Context
		own    string
		others string
	}{
		"team run under the data dir, slug folder": {
			ctx: WithToolWorkspace(context.Background(), filepath.Join(dataDir, "tenants", "tenant-a", "teams", "team-1", "task-1")),
			own: skill("tenant-a"), others: skill("tenant-b"),
		},
		"cron run": {
			ctx: WithToolWorkspace(context.Background(), filepath.Join(root, "workspace", "tenants", "tenant-a", "cron-1")),
			own: skill("tenant-a"), others: skill("tenant-b"),
		},
		"zalo dm run": {
			ctx: WithToolWorkspace(context.Background(), filepath.Join(root, "workspace", "tenants", "tenant-a", "zalo-x", "dm_1")),
			own: skill("tenant-a"), others: skill("tenant-b"),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			run := func(p string) bool {
				res := tool.Execute(c.ctx, map[string]any{"command": "python3 " + p})
				return strings.Contains(res.ForLLM, "command denied by safety policy")
			}
			if run(c.own) {
				t.Errorf("own skills-store must be readable: %s", c.own)
			}
			if !run(c.others) {
				t.Errorf("another tenant's skills-store must be denied: %s", c.others)
			}
		})
	}
}

// Zalo and cron runs carry only the tenant id, so team_tasks puts the team workspace under
// <dataDir>/tenants/<uuid>/teams while the skills live under tenants/<slug>/skills-store.
func TestExecDataDir_SlugResolvedFromTheTenantIDForTeamWorkspaces(t *testing.T) {
	tool, dataDir, _ := gatewayExecTool(t)
	tid := uuid.MustParse("019d542d-5c1f-74e9-9e67-f65044b7445c")
	calls := 0
	tool.SetTenantSlugLookup(func(ctx context.Context, id uuid.UUID) string {
		calls++
		if id == tid {
			return "tenant-a"
		}
		return ""
	})
	skill := func(tenant string) string {
		return filepath.Join(dataDir, "tenants", tenant, "skills-store", "sales-of-day", "7", "scripts", "format_report.py")
	}
	teamWS := filepath.Join(dataDir, "tenants", tid.String(), "teams", "team-1", "task-1")
	cronWS := filepath.Join(filepath.Dir(dataDir), "workspace", "tenants", "tenant-a", "cron-1")
	for name, workspace := range map[string]string{"team workspace under the uuid folder": teamWS, "cron workspace": cronWS} {
		ctx := store.WithTenantID(WithToolWorkspace(context.Background(), workspace), tid)
		denied := func(p string) bool {
			return strings.Contains(tool.Execute(ctx, map[string]any{"command": "python3 " + p}).ForLLM, "command denied by safety policy")
		}
		if denied(skill("tenant-a")) {
			t.Errorf("%s: own skills-store (slug folder) must be readable", name)
		}
		if !denied(skill("tenant-b")) {
			t.Errorf("%s: another tenant's skills-store must be denied", name)
		}
		if !denied(filepath.Join(dataDir, "tenants", "tenant-a", "teams", "team-1", "notes.txt")) {
			t.Errorf("%s: the tenant's non-skill data must stay denied", name)
		}
	}
	if calls != 1 {
		t.Errorf("slug lookup must be cached per tenant, got %d calls", calls)
	}
}

func TestExecDataDir_FailedSlugLookupFallsBackToTheUUIDFolder(t *testing.T) {
	tool, dataDir, _ := gatewayExecTool(t)
	tid := uuid.MustParse("019d542d-5c1f-74e9-9e67-f65044b7445c")
	tool.SetTenantSlugLookup(func(context.Context, uuid.UUID) string { return "" })
	ctx := store.WithTenantID(WithToolWorkspace(context.Background(), filepath.Join(dataDir, "elsewhere")), tid)
	run := func(tenant string) bool {
		p := filepath.Join(dataDir, "tenants", tenant, "skills-store", "s", "1", "a.py")
		return strings.Contains(tool.Execute(ctx, map[string]any{"command": "python3 " + p}).ForLLM, "command denied by safety policy")
	}
	if run(tid.String()) {
		t.Errorf("uuid-named skills-store of the calling tenant must be readable")
	}
	if !run("tenant-b") {
		t.Errorf("another tenant must stay denied")
	}
}

func TestExecDataDir_QuotedDotDotTokenIsDenied(t *testing.T) {
	tool, dataDir, workspace := gatewayExecTool(t)
	own := filepath.Join(dataDir, "tenants", "tenant-a", "skills-store", "report-demo")
	for name, cmd := range map[string]string{
		"single quotes": "python3 - <<'PY'\nimport os\nprint(open(os.path.join('" + own + "', '..', '..', '..', 'config.json')).read())\nPY",
		"double quotes": "python3 - <<'PY'\nimport os\nprint(open(os.path.join(\"" + own + "\", \"..\", \"config.json\")).read())\nPY",
	} {
		if !execDenied(t, tool, workspace, cmd) {
			t.Errorf("%s: a quoted '..' token must be denied", name)
		}
	}
}
