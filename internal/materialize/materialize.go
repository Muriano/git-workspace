// Package materialize creates sub-repo checkouts inside umbrella worktrees.
package materialize

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
)

// Spec describes one checkout to create.
type Spec struct {
	Source string // main clone of the sub-repo (in the umbrella's main checkout)
	Dest   string // where the checkout goes
	URL    string // real remote URL (clone strategy rewrites origin to it)
	Base   string // repo default branch, e.g. main
	Branch string // branch to check out; "" or == Base means detached at origin/Base
}

// startPoint prefers origin/<base>, falling back to the local branch.
func startPoint(ctx context.Context, dir, base string) string {
	if gitx.HasRef(ctx, dir, "refs/remotes/origin/"+base) {
		return "origin/" + base
	}
	return base
}

// Worktree adds a `git worktree` of Source at Dest.
func Worktree(ctx context.Context, s Spec) error {
	if err := os.MkdirAll(filepath.Dir(s.Dest), 0o755); err != nil {
		return err
	}
	sp := startPoint(ctx, s.Source, s.Base)
	args := []string{"worktree", "add"}
	switch {
	case s.Branch == "" || s.Branch == s.Base:
		args = append(args, "--detach", s.Dest, sp)
	case gitx.HasRef(ctx, s.Source, "refs/heads/"+s.Branch):
		args = append(args, s.Dest, s.Branch)
	default:
		args = append(args, "--no-track", "-b", s.Branch, s.Dest, sp)
	}
	_, err := gitx.Run(ctx, s.Source, args...)
	return err
}

// Clone makes a local clone of Source at Dest (objects hard-linked), points origin
// at the real URL and copies Source's origin/* refs so no network is needed.
func Clone(ctx context.Context, s Spec) error {
	if err := os.MkdirAll(filepath.Dir(s.Dest), 0o755); err != nil {
		return err
	}
	if _, err := gitx.Run(ctx, filepath.Dir(s.Dest), "clone", "--quiet", "--local", "--no-checkout", s.Source, s.Dest); err != nil {
		return err
	}
	steps := [][]string{
		{"remote", "set-url", "origin", s.URL},
		{"fetch", "--quiet", "--prune", "--no-tags", s.Source, "+refs/remotes/origin/*:refs/remotes/origin/*", "+refs/tags/*:refs/tags/*"},
	}
	if s.URL == "" {
		steps = steps[1:]
	}
	for _, a := range steps {
		if _, err := gitx.Run(ctx, s.Dest, a...); err != nil {
			return err
		}
	}
	sp := startPoint(ctx, s.Dest, s.Base)
	var err error
	switch {
	case s.Branch == "" || s.Branch == s.Base:
		_, err = gitx.Run(ctx, s.Dest, "switch", "--quiet", "-C", s.Base, sp)
		if err == nil && strings.HasPrefix(sp, "origin/") {
			_, err = gitx.Run(ctx, s.Dest, "branch", "--quiet", "--set-upstream-to", sp)
		}
	case gitx.HasRef(ctx, s.Source, "refs/heads/"+s.Branch):
		_, err = gitx.Run(ctx, s.Dest, "switch", "--quiet", "-C", s.Branch, "refs/remotes/origin/"+s.Branch)
		if err != nil {
			// branch exists only locally in Source: take it from there
			if _, ferr := gitx.Run(ctx, s.Dest, "fetch", "--quiet", s.Source, s.Branch); ferr != nil {
				return ferr
			}
			_, err = gitx.Run(ctx, s.Dest, "switch", "--quiet", "-C", s.Branch, "FETCH_HEAD")
		}
	default:
		_, err = gitx.Run(ctx, s.Dest, "switch", "--quiet", "--no-track", "-c", s.Branch, sp)
	}
	if err != nil {
		return fmt.Errorf("checkout in %s: %w", s.Dest, err)
	}
	return nil
}

// Kind tells how a sub-repo checkout was created: "worktree" (a linked worktree:
// its git dir differs from the common dir), "clone" (a .git directory) or
// "submodule" (a .git file pointing at a separate git dir). "" if not a checkout.
func Kind(ctx context.Context, dir string) string {
	st, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil {
		return ""
	}
	if st.IsDir() {
		return "clone"
	}
	gd, err1 := gitx.GitDir(ctx, dir)
	cd, err2 := gitx.CommonDir(ctx, dir)
	if err1 != nil || err2 != nil {
		return ""
	}
	if filepath.Clean(gd) != filepath.Clean(cd) {
		return "worktree"
	}
	return "submodule"
}
