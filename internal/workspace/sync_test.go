package workspace

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Muriano/git-workspace/internal/testutil"
)

func clone(t *testing.T) (base, dir string) {
	testutil.Isolate(t)
	base = testutil.Dir(t)
	url := testutil.Remote(t, base, "svc")
	dir = filepath.Join(base, "svc")
	testutil.Git(t, base, "clone", "--quiet", url, dir)
	return base, dir
}

func head(t *testing.T, dir, ref string) string { return testutil.Git(t, dir, "rev-parse", ref) }

func TestSyncFastForwardsCheckedOutMain(t *testing.T) {
	base, dir := clone(t)
	testutil.Push(t, base, "svc", "a.txt")
	r := SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActUpdated || head(t, dir, "main") != head(t, dir, "origin/main") {
		t.Fatalf("want updated main, got %+v", r)
	}
}

func TestSyncMovesMainNotCheckedOut(t *testing.T) {
	base, dir := clone(t)
	testutil.Git(t, dir, "switch", "--quiet", "-c", "feat")
	testutil.Push(t, base, "svc", "a.txt")
	r := SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActUpdated || head(t, dir, "main") != head(t, dir, "origin/main") {
		t.Fatalf("want main moved by update-ref, got %+v", r)
	}
	if b := testutil.Git(t, dir, "branch", "--show-current"); b != "feat" {
		t.Fatalf("HEAD moved to %s", b)
	}
}

func TestSyncSkipsDirtyMain(t *testing.T) {
	base, dir := clone(t)
	testutil.Push(t, base, "svc", "a.txt")
	testutil.Write(t, filepath.Join(dir, "README.md"), "local edit\n")
	before := head(t, dir, "main")
	r := SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActSkipped || !strings.Contains(r.Reason, "uncommitted") || head(t, dir, "main") != before {
		t.Fatalf("want skip on dirty, got %+v", r)
	}
}

func TestSyncSkipsUnpushedMain(t *testing.T) {
	base, dir := clone(t)
	testutil.Commit(t, dir, "local.txt")
	testutil.Push(t, base, "svc", "a.txt")
	before := head(t, dir, "main")
	r := SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActSkipped || !strings.Contains(r.Reason, "diverged") || head(t, dir, "main") != before {
		t.Fatalf("want skip on diverged, got %+v", r)
	}
	_, dir2 := clone(t)
	testutil.Commit(t, dir2, "local.txt")
	r = SyncRepo(context.Background(), "svc", dir2, "main", false, false)
	if r.Action != ActSkipped || !strings.Contains(r.Reason, "not pushed") {
		t.Fatalf("want skip on unpushed, got %+v", r)
	}
}

func TestSyncSkipsDetachedWithOwnCommits(t *testing.T) {
	_, dir := clone(t)
	testutil.Git(t, dir, "switch", "--quiet", "--detach")
	testutil.Commit(t, dir, "orphan.txt")
	sha := head(t, dir, "HEAD")
	r := SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActSkipped || head(t, dir, "HEAD") != sha {
		t.Fatalf("want skip on detached with commits, got %+v", r)
	}
}

func TestSyncAttachesCleanDetached(t *testing.T) {
	base, dir := clone(t)
	testutil.Git(t, dir, "switch", "--quiet", "--detach")
	testutil.Git(t, dir, "branch", "--quiet", "-D", "main")
	testutil.Push(t, base, "svc", "a.txt")
	r := SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActUpdated || testutil.Git(t, dir, "branch", "--show-current") != "main" {
		t.Fatalf("want attached to main, got %+v", r)
	}
}

func TestSyncMainHeldByAnotherWorktree(t *testing.T) {
	base, dir := clone(t)
	testutil.Git(t, dir, "switch", "--quiet", "-c", "feat")
	other := filepath.Join(base, "other")
	testutil.Git(t, dir, "worktree", "add", "--quiet", other, "main")
	testutil.Push(t, base, "svc", "a.txt")
	r := SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActUpdated || head(t, other, "HEAD") != head(t, dir, "origin/main") {
		t.Fatalf("want ff in holder worktree, got %+v", r)
	}
	if out := testutil.Git(t, other, "status", "--porcelain"); out != "" {
		t.Fatalf("holder worktree left dirty: %s", out)
	}
	testutil.Push(t, base, "svc", "b.txt")
	testutil.Write(t, filepath.Join(other, "README.md"), "edit\n")
	r = SyncRepo(context.Background(), "svc", dir, "main", false, false)
	if r.Action != ActSkipped || !strings.Contains(r.Reason, "checked out at") {
		t.Fatalf("want skip when holder is dirty, got %+v", r)
	}
}

func TestSyncRebase(t *testing.T) {
	base, dir := clone(t)
	testutil.Git(t, dir, "switch", "--quiet", "-c", "feat")
	testutil.Commit(t, dir, "feat.txt")
	testutil.Push(t, base, "svc", "a.txt")
	r := SyncRepo(context.Background(), "svc", dir, "main", true, false)
	if !r.Rebased || !testutil.Ok(dir, "merge-base", "--is-ancestor", "origin/main", "HEAD") {
		t.Fatalf("want rebased, got %+v", r)
	}
}

func TestSyncRebaseConflictAborts(t *testing.T) {
	base, dir := clone(t)
	testutil.Git(t, dir, "switch", "--quiet", "-c", "feat")
	testutil.Write(t, filepath.Join(dir, "README.md"), "mine\n")
	testutil.Git(t, dir, "commit", "--quiet", "-am", "mine")
	seed := filepath.Join(base, "seed", "svc")
	testutil.Write(t, filepath.Join(seed, "README.md"), "theirs\n")
	testutil.Git(t, seed, "commit", "--quiet", "-am", "theirs")
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:main")
	before := head(t, dir, "HEAD")
	r := SyncRepo(context.Background(), "svc", dir, "main", true, false)
	if r.Action != ActSkipped || head(t, dir, "HEAD") != before {
		t.Fatalf("want aborted rebase, got %+v", r)
	}
	if out := testutil.Git(t, dir, "status", "--porcelain"); out != "" {
		t.Fatalf("tree left dirty after abort: %s", out)
	}
}
