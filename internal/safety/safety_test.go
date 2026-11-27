package safety

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Muriano/git-workspace/internal/testutil"
)

func setup(t *testing.T) (string, string) {
	testutil.Isolate(t)
	base := testutil.Dir(t)
	url := testutil.Remote(t, base, "svc")
	dir := filepath.Join(base, "svc")
	testutil.Git(t, base, "clone", "--quiet", url, dir)
	return base, dir
}

func has(rs []string, sub string) bool {
	for _, r := range rs {
		if strings.Contains(r, sub) {
			return true
		}
	}
	return false
}

func TestCleanCloneIsSafe(t *testing.T) {
	_, dir := setup(t)
	if rs := Check(context.Background(), dir, Options{Offline: true}); len(rs) != 0 {
		t.Fatalf("want safe, got %v", rs)
	}
}

func TestBlocks(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		prep func(t *testing.T, dir string)
		want string
	}{
		"uncommitted": {func(t *testing.T, d string) { testutil.Write(t, filepath.Join(d, "x"), "x") }, "uncommitted"},
		"stash": {func(t *testing.T, d string) {
			testutil.Write(t, filepath.Join(d, "README.md"), "y")
			testutil.Git(t, d, "stash", "--quiet")
		}, "stash"},
		"env": {func(t *testing.T, d string) {
			testutil.Write(t, filepath.Join(d, ".gitignore"), ".env\n")
			testutil.Git(t, d, "add", ".gitignore")
			testutil.Git(t, d, "commit", "--quiet", "-m", "ignore")
			testutil.Git(t, d, "push", "--quiet", "origin", "main")
			testutil.Write(t, filepath.Join(d, ".env"), "SECRET=1")
		}, "secrets"},
		"unpushed": {func(t *testing.T, d string) { testutil.Commit(t, d, "local.txt") }, "on no remote"},
		"detached": {func(t *testing.T, d string) {
			testutil.Git(t, d, "switch", "--quiet", "--detach")
			testutil.Commit(t, d, "orphan.txt")
		}, "detached"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, dir := setup(t)
			c.prep(t, dir)
			if rs := Check(ctx, dir, Options{Offline: true}); !has(rs, c.want) {
				t.Fatalf("want %q in %v", c.want, rs)
			}
		})
	}
}

func TestSharedStoreIgnoresCommits(t *testing.T) {
	_, dir := setup(t)
	testutil.Commit(t, dir, "local.txt")
	if rs := Check(context.Background(), dir, Options{SharedStore: true, Offline: true}); len(rs) != 0 {
		t.Fatalf("worktree commits live in the shared store, want safe, got %v", rs)
	}
}

func TestEnvExampleIsNotSecret(t *testing.T) {
	if sensitive(".env.example") || !sensitive("app/.env.local") || !sensitive("prod.tfvars") {
		t.Fatal("sensitive() misclassifies")
	}
}

func TestSharedStoreStillBlocksDetachedCommits(t *testing.T) {
	base, dir := setup(t)
	wt := filepath.Join(base, "wt")
	testutil.Git(t, dir, "worktree", "add", "--quiet", "--detach", wt)
	testutil.Commit(t, wt, "orphan.txt")
	if rs := Check(context.Background(), wt, Options{SharedStore: true, Offline: true}); !has(rs, "detached") {
		t.Fatalf("detached commits in a worktree are lost on removal, want blocked, got %v", rs)
	}
}

func TestSquashMergedBranchIsSafe(t *testing.T) {
	base, dir := setup(t)
	testutil.Git(t, dir, "switch", "--quiet", "-c", "feat")
	testutil.Commit(t, dir, "feat.txt")
	// the PR ref keeps the tip after the branch is deleted on the remote
	testutil.Git(t, dir, "push", "--quiet", "origin", "HEAD:refs/pull/7/head")
	_ = base
	if rs := Check(context.Background(), dir, Options{}); len(rs) != 0 {
		t.Fatalf("tip equals refs/pull/7/head, want safe, got %v", rs)
	}
	testutil.Commit(t, dir, "more.txt")
	if rs := Check(context.Background(), dir, Options{}); !has(rs, "on no remote") {
		t.Fatalf("new commit after the PR ref, want blocked, got %v", rs)
	}
}
