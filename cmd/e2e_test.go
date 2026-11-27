package cmd_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Muriano/git-workspace/internal/testutil"
)

var bin string

func TestMain(m *testing.M) {
	d, err := os.MkdirTemp("", "gw-bin")
	if err != nil {
		panic(err)
	}
	bin = filepath.Join(d, "git-workspace")
	if out, err := exec.Command("go", "build", "-o", bin, "..").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(d)
	os.Exit(code)
}

// gw runs the binary in dir with JSON output; returns decoded stdout and exit code.
func gw(t *testing.T, dir string, args ...string) (map[string]any, int) {
	t.Helper()
	c := exec.Command(bin, append([]string{"--format", "json", "--offline"}, args...)...)
	c.Dir = dir
	var out, errb strings.Builder
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if s := out.String(); s != "" {
		if jerr := json.Unmarshal([]byte(s), &v); jerr != nil {
			t.Fatalf("bad json from %v: %v\n%s", args, jerr, s)
		}
	}
	if code == 1 || code == 2 {
		v = map[string]any{"stderr": errb.String()}
	}
	return v, code
}

func must(t *testing.T, dir string, args ...string) map[string]any {
	t.Helper()
	v, code := gw(t, dir, args...)
	if code != 0 {
		t.Fatalf("%v: exit %d: %v", args, code, v)
	}
	return v
}

// umbrella builds remotes api/web + an umbrella with workspace.repos, initialized.
func umbrella(t *testing.T) (base, root string) {
	testutil.Isolate(t)
	base = testutil.Dir(t)
	api := testutil.Remote(t, base, "api")
	web := testutil.Remote(t, base, "web")
	umb := testutil.Remote(t, base, "umb")
	root = filepath.Join(base, "umb")
	testutil.Git(t, base, "clone", "--quiet", umb, root)
	testutil.Write(t, filepath.Join(root, "workspace.repos"), "workspace/api "+api+" main\nworkspace/bots/web "+web+" main\n")
	must(t, root, "init", "--import", "auto")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "--quiet", "-m", "workspace")
	testutil.Git(t, root, "push", "--quiet", "origin", "main")
	return base, root
}

func TestInitImportAndStatus(t *testing.T) {
	_, root := umbrella(t)
	v := must(t, root, "status")
	repos := v["repos"].([]any)
	if len(repos) != 2 || !repos[1].(map[string]any)["present"].(bool) {
		t.Fatalf("unexpected status %v", v)
	}
	if b, _ := os.ReadFile(filepath.Join(root, ".gitignore")); !strings.Contains(string(b), "/workspace/") {
		t.Fatal(".gitignore not updated")
	}
	// works from inside a sub-repo too
	must(t, filepath.Join(root, "workspace", "api"), "status")
}

func TestWorktreeLifecycleBothStrategies(t *testing.T) {
	for _, strategy := range []string{"worktree", "clone"} {
		t.Run(strategy, func(t *testing.T) {
			base, root := umbrella(t)
			v := must(t, root, "worktree", "add", "feat/x", "--repos", "api", "--strategy", strategy)
			wt := v["path"].(string)
			if wt != filepath.Join(base, "worktrees", "umb", "feat-x") {
				t.Fatalf("unexpected path %s", wt)
			}
			api := filepath.Join(wt, "workspace", "api")
			if b := testutil.Git(t, api, "branch", "--show-current"); b != "feat/x" {
				t.Fatalf("sub-repo on %q", b)
			}
			if _, err := os.Stat(filepath.Join(wt, "workspace", "bots", "web")); err == nil {
				t.Fatal("web should not be materialized")
			}
			must(t, wt, "use", "web")
			if b := testutil.Git(t, filepath.Join(wt, "workspace", "bots", "web"), "branch", "--show-current"); b != "feat/x" {
				t.Fatalf("web on %q", b)
			}
			// unsaved work blocks, all or nothing
			testutil.Write(t, filepath.Join(api, "wip.txt"), "wip")
			if _, code := gw(t, root, "worktree", "rm", "feat/x"); code != 3 {
				t.Fatalf("want exit 3, got %d", code)
			}
			if _, err := os.Stat(filepath.Join(wt, "WORKSPACE-CLOSE-BLOCKED.txt")); err != nil {
				t.Fatal("marker missing")
			}
			if _, err := os.Stat(filepath.Join(wt, "workspace", "bots", "web")); err != nil {
				t.Fatal("blocked rm must not remove anything")
			}
			testutil.Git(t, api, "add", ".")
			testutil.Git(t, api, "commit", "--quiet", "-m", "wip")
			_, code := gw(t, root, "worktree", "rm", "feat/x")
			if strategy == "clone" {
				if code != 3 {
					t.Fatalf("clone with unpushed commit must block, got %d", code)
				}
				testutil.Git(t, api, "push", "--quiet", "origin", "feat/x")
				_, code = gw(t, root, "worktree", "rm", "feat/x")
			}
			if code != 0 {
				t.Fatalf("rm exit %d", code)
			}
			if _, err := os.Stat(wt); err == nil {
				t.Fatal("worktree still there")
			}
			if strategy == "worktree" {
				// commit survives in the main clone
				testutil.Git(t, filepath.Join(root, "workspace", "api"), "log", "-1", "feat/x")
			}
		})
	}
}

func TestDropRefusesUnsaved(t *testing.T) {
	_, root := umbrella(t)
	api := filepath.Join(root, "workspace", "api")
	testutil.Commit(t, api, "local.txt")
	if _, code := gw(t, root, "drop", "api"); code != 3 {
		t.Fatalf("want 3, got %d", code)
	}
	if _, err := os.Stat(api); err != nil {
		t.Fatal("api removed despite unpushed commit")
	}
	must(t, root, "drop", "web")
	if _, err := os.Stat(filepath.Join(root, "workspace", "bots", "web", ".git")); err == nil {
		t.Fatal("web not removed")
	}
}

func TestManifestEscapeRejected(t *testing.T) {
	_, root := umbrella(t)
	p := filepath.Join(root, ".gitworkspace.yaml")
	b, _ := os.ReadFile(p)
	testutil.Write(t, p, strings.Replace(string(b), "path: api", "path: ../../evil", 1))
	if v, code := gw(t, root, "status"); code != 1 || !strings.Contains(v["stderr"].(string), "invalid") {
		t.Fatalf("want invalid manifest, got %d %v", code, v)
	}
}

func TestBranchAcrossRepos(t *testing.T) {
	_, root := umbrella(t)
	must(t, root, "branch", "feat/z")
	for _, d := range []string{root, filepath.Join(root, "workspace", "api"), filepath.Join(root, "workspace", "bots", "web")} {
		if b := testutil.Git(t, d, "branch", "--show-current"); b != "feat/z" {
			t.Fatalf("%s on %q", d, b)
		}
	}
	v := must(t, root, "exec", "--", "git", "branch", "--show-current")
	for _, r := range v["results"].([]any) {
		if out := r.(map[string]any)["output"].(string); strings.TrimSpace(out) != "feat/z" {
			t.Fatalf("exec output %q", out)
		}
	}
}

// submodule umbrella with api at workspace/api.
func subUmbrella(t *testing.T) (base, root string) {
	testutil.Isolate(t)
	base = testutil.Dir(t)
	api := testutil.Remote(t, base, "api")
	umb := testutil.Remote(t, base, "umb")
	root = filepath.Join(base, "umb")
	testutil.Git(t, base, "clone", "--quiet", umb, root)
	testutil.Git(t, root, "submodule", "add", "--quiet", "-b", "main", api, "workspace/api")
	testutil.Git(t, root, "commit", "--quiet", "-m", "subs")
	must(t, root, "init", "--import", "auto")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "--quiet", "-m", "manifest")
	testutil.Git(t, root, "push", "--quiet", "origin", "main")
	return base, root
}

func TestSubmoduleWorktreeAndPin(t *testing.T) {
	base, root := subUmbrella(t)
	v := must(t, root, "worktree", "add", "feat/s", "--repos", "api")
	wt := v["path"].(string)
	if out := testutil.Git(t, wt, "submodule", "status"); strings.HasPrefix(out, "-") {
		t.Fatalf("submodule not seen as populated: %s", out)
	}
	must(t, root, "worktree", "rm", "feat/s")
	if _, err := os.Stat(wt); err == nil {
		t.Fatal("worktree still there")
	}
	// pin: refuse unpushed HEAD, then pin a pushed one
	testutil.Push(t, base, "api", "new.txt")
	api := filepath.Join(root, "workspace", "api")
	testutil.Git(t, api, "pull", "--quiet", "--ff-only", "origin", "main")
	testutil.Git(t, root, "switch", "--quiet", "-c", "side")
	if _, code := gw(t, root, "pin"); code != 1 {
		t.Fatal("pin off the default branch must fail")
	}
	testutil.Git(t, root, "switch", "--quiet", "main")
	must(t, root, "pin")
	if out := testutil.Git(t, root, "status", "--porcelain"); out != "" {
		t.Fatalf("pointer not committed: %s", out)
	}
	testutil.Commit(t, api, "local.txt")
	if _, code := gw(t, root, "pin"); code != 1 {
		t.Fatal("pin of an unpushed commit must fail")
	}
}

func TestSubmoduleWorktreeRmKeepsGitlinkDir(t *testing.T) {
	_, root := subUmbrella(t)
	v := must(t, root, "worktree", "add", "feat/g", "--repos", "api")
	wt := v["path"].(string)
	must(t, wt, "drop", "api")
	if out := testutil.Git(t, wt, "status", "--porcelain"); out != "" {
		t.Fatalf("dropping a sub-repo must not look like a deleted gitlink: %s", out)
	}
}

func TestMigrateKeepsUnpushedWork(t *testing.T) {
	_, root := subUmbrella(t)
	api := filepath.Join(root, "workspace", "api")
	testutil.Git(t, api, "switch", "--quiet", "-c", "local")
	testutil.Commit(t, api, "local.txt")
	sha := testutil.Git(t, api, "rev-parse", "HEAD")
	must(t, root, "migrate")
	if got := testutil.Git(t, api, "rev-parse", "local"); got != sha {
		t.Fatal("unpushed branch lost")
	}
	if fi, err := os.Stat(filepath.Join(api, ".git")); err != nil || !fi.IsDir() {
		t.Fatal("git dir not moved into the checkout")
	}
	testutil.Git(t, root, "commit", "--quiet", "-m", "migrate")
	if out := testutil.Git(t, root, "status", "--porcelain"); out != "" {
		t.Fatalf("umbrella not clean after migrate: %s", out)
	}
	v := must(t, root, "status")
	if v["umbrella"].(map[string]any)["layout"] != "clones" {
		t.Fatal("layout not switched")
	}
}

func TestAgentContextAndSkills(t *testing.T) {
	_, root := umbrella(t)
	v := must(t, root, "agent-context")
	if len(v["commands"].([]any)) < 15 || v["workspace"] == nil {
		t.Fatalf("thin agent-context: %v", v)
	}
	home := testutil.Dir(t)
	c := exec.Command(bin, "skills", "install", "--agent", "claude", "--format", "json")
	c.Env = append(os.Environ(), "HOME="+home)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude/skills/git-workspace/SKILL.md")); err != nil || !strings.Contains(string(b), "name: git-workspace") {
		t.Fatal("skill not installed")
	}
}

func TestDropRefusesMainCloneWithLinkedWorktrees(t *testing.T) {
	_, root := umbrella(t)
	v := must(t, root, "worktree", "add", "feat/l", "--repos", "api")
	if _, code := gw(t, root, "drop", "api", "--force"); code != 3 {
		t.Fatalf("dropping a clone that backs other worktrees must be refused, got %d", code)
	}
	if out := testutil.Git(t, filepath.Join(v["path"].(string), "workspace", "api"), "status", "--porcelain"); out != "" {
		t.Fatalf("linked checkout damaged: %s", out)
	}
}

func TestWorktreeRmBlocksOnUmbrellaSecrets(t *testing.T) {
	_, root := umbrella(t)
	testutil.Write(t, filepath.Join(root, ".gitignore"), "/workspace/\n.env\n")
	testutil.Git(t, root, "commit", "--quiet", "-am", "ignore env")
	v := must(t, root, "worktree", "add", "feat/e", "--repos", "api")
	wt := v["path"].(string)
	testutil.Write(t, filepath.Join(wt, ".env"), "TOKEN=1")
	if _, code := gw(t, root, "worktree", "rm", "feat/e"); code != 3 {
		t.Fatalf("umbrella .env must block, got %d", code)
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); err != nil {
		t.Fatal(".env deleted")
	}
}

func TestManySubmodulesInitInParallel(t *testing.T) {
	testutil.Isolate(t)
	base := testutil.Dir(t)
	umb := testutil.Remote(t, base, "umb")
	root := filepath.Join(base, "umb")
	testutil.Git(t, base, "clone", "--quiet", umb, root)
	for i := 0; i < 10; i++ {
		n := "r" + string(rune('a'+i))
		testutil.Git(t, root, "submodule", "add", "--quiet", testutil.Remote(t, base, n), "workspace/"+n)
	}
	testutil.Git(t, root, "commit", "--quiet", "-m", "subs")
	testutil.Git(t, root, "push", "--quiet", "origin", "main")
	fresh := filepath.Join(base, "fresh")
	testutil.Git(t, base, "clone", "--quiet", umb, fresh)
	v := must(t, fresh, "-j", "10", "init", "--import", "auto")
	if n := len(v["repos"].([]any)); n != 10 {
		t.Fatalf("want 10 repos, got %d", n)
	}
	if out := testutil.Git(t, fresh, "submodule", "status"); strings.Contains(out, "\n-") || strings.HasPrefix(out, "-") {
		t.Fatalf("some submodules not initialized:\n%s", out)
	}
}

// A malicious umbrella commits `workspace -> ..`: nothing may be removed or cloned outside.
func TestSymlinkedWorkspaceDirCannotEscape(t *testing.T) {
	testutil.Isolate(t)
	base := testutil.Dir(t)
	api := testutil.Remote(t, base, "api")
	root := filepath.Join(base, "evil")
	testutil.Git(t, base, "init", "--quiet", "-b", "main", root)
	victim := filepath.Join(base, "victim-api")
	testutil.Git(t, base, "clone", "--quiet", api, victim)
	if err := os.Symlink("..", filepath.Join(root, "workspace")); err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(root, ".gitworkspace.yaml"),
		"version: 1\ndir: workspace\nlayout: clones\nrepos:\n  - name: api\n    path: victim-api\n    url: "+api+"\n    branch: main\n")
	for _, args := range [][]string{{"drop", "api"}, {"drop", "api", "--force"}, {"repo", "rm", "api", "--force"}} {
		gw(t, root, args...)
		if _, err := os.Stat(filepath.Join(victim, "README.md")); err != nil {
			t.Fatalf("%v deleted a directory outside the umbrella", args)
		}
	}
	testutil.Write(t, filepath.Join(root, ".gitworkspace.yaml"),
		"version: 1\ndir: workspace\nlayout: clones\nrepos:\n  - name: api\n    path: new-api\n    url: "+api+"\n    branch: main\n")
	gw(t, root, "use", "api")
	if _, err := os.Stat(filepath.Join(base, "new-api")); err == nil {
		t.Fatal("use cloned outside the umbrella")
	}
}

func TestWorktreeRootFromManifestIsConfined(t *testing.T) {
	_, root := umbrella(t)
	p := filepath.Join(root, ".gitworkspace.yaml")
	b, _ := os.ReadFile(p)
	for _, bad := range []string{"../../.vim/pack/x/start", "/tmp/x", "../../x", "../.config/x"} {
		testutil.Write(t, p, strings.Replace(string(b), "root: ../worktrees/{repo}", "root: "+bad, 1))
		if _, code := gw(t, root, "worktree", "add", "feat"); code != 1 {
			t.Fatalf("root %q accepted (exit %d)", bad, code)
		}
	}
}

func TestWorktreeRootThroughCommittedSymlink(t *testing.T) {
	base, root := umbrella(t)
	target := filepath.Join(base, "fakehome", ".vim", "pack", "x", "start")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "wt")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, ".gitworkspace.yaml")
	b, _ := os.ReadFile(p)
	testutil.Write(t, p, strings.Replace(string(b), "root: ../worktrees/{repo}", "root: ../umb/wt", 1))
	if _, code := gw(t, root, "worktree", "add", "feat"); code != 1 {
		t.Fatalf("worktree created through a symlink (exit %d)", code)
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Fatal("files written through the symlink")
	}
}
