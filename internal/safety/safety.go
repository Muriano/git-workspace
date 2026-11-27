// Package safety decides whether a sub-repo checkout can be deleted without losing work.
package safety

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
)

// Options tunes the check.
type Options struct {
	// SharedStore is true for `git worktree` checkouts: commits live in the main
	// clone's object store and survive removal, so only the work tree matters.
	SharedStore bool
	// Offline skips the `ls-remote refs/pull/*/head` lookup.
	Offline bool
}

// sensitive matches ignored files that are usually irreplaceable local secrets.
func sensitive(p string) bool {
	b := path.Base(p)
	switch {
	case b == ".env.example" || b == ".env.sample" || b == ".env.template":
		return false
	case b == ".env" || strings.HasPrefix(b, ".env."),
		strings.HasSuffix(b, ".tfvars"), strings.HasSuffix(b, ".tfstate"),
		strings.HasSuffix(b, ".pem"), strings.HasSuffix(b, ".key"), strings.HasSuffix(b, ".p12"),
		strings.HasPrefix(b, "id_rsa"), strings.HasPrefix(b, "id_ed25519"),
		b == "credentials.json" || strings.HasSuffix(b, ".kubeconfig"):
		return true
	}
	return false
}

// Check returns human-readable reasons why dir holds unsaved work (empty = safe).
func Check(ctx context.Context, dir string, o Options) []string {
	var reasons []string
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	if !gitx.IsRepo(ctx, dir) {
		ents, _ := os.ReadDir(dir)
		if len(ents) > 0 {
			return []string{"not a git repository but not empty"}
		}
		return nil
	}
	if out, err := gitx.Run(ctx, dir, "status", "--porcelain", "--ignore-submodules=none"); err != nil {
		return []string{"cannot read status: " + err.Error()}
	} else if n := len(gitx.Lines(out)); n > 0 {
		reasons = append(reasons, fmt.Sprintf("%d uncommitted change(s)", n))
	}
	if out, _ := gitx.Run(ctx, dir, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "--no-empty-directory"); out != "" {
		var hits []string
		for _, f := range gitx.Lines(out) {
			if sensitive(strings.TrimSuffix(f, "/")) {
				hits = append(hits, f)
			}
		}
		if len(hits) > 0 {
			reasons = append(reasons, "ignored local secrets: "+strings.Join(hits, ", "))
		}
	}
	if !o.SharedStore {
		if out, _ := gitx.Run(ctx, dir, "stash", "list"); out != "" {
			reasons = append(reasons, fmt.Sprintf("%d stash(es)", len(gitx.Lines(out))))
		}
		reasons = append(reasons, unpushed(ctx, dir, o.Offline)...)
	} else {
		reasons = append(reasons, detached(ctx, dir)...)
	}
	// nested submodules
	if subs, _ := gitx.Run(ctx, dir, "config", "-f", ".gitmodules", "--get-regexp", `^submodule\..*\.path$`); subs != "" {
		for _, l := range gitx.Lines(subs) {
			_, p, _ := strings.Cut(l, " ")
			for _, r := range Check(ctx, filepath.Join(dir, p), Options{Offline: o.Offline}) {
				reasons = append(reasons, p+": "+r)
			}
		}
	}
	return reasons
}

// unpushed lists local commits reachable from branches or a detached HEAD but from no remote.
// A branch whose tip matches a refs/pull/*/head (squash-merged then deleted) counts as safe.
func unpushed(ctx context.Context, dir string, offline bool) []string {
	var reasons []string
	tips := map[string]string{} // sha -> label
	out, _ := gitx.Run(ctx, dir, "for-each-ref", "--format=%(objectname) %(refname:short)", "refs/heads")
	for _, l := range gitx.Lines(out) {
		sha, br, _ := strings.Cut(l, " ")
		if n, _ := gitx.Run(ctx, dir, "rev-list", "--count", sha, "--not", "--remotes"); n != "" && n != "0" {
			tips[sha] = "branch " + br + " has " + n + " commit(s) on no remote"
		}
	}
	reasons = append(reasons, detached(ctx, dir)...)
	if len(tips) > 0 && !offline {
		if prs, err := gitx.Run(ctx, dir, "ls-remote", "origin", "refs/pull/*/head"); err == nil {
			for _, l := range gitx.Lines(prs) {
				sha, _, _ := strings.Cut(l, "\t")
				delete(tips, sha)
			}
		}
	}
	var rest []string
	for _, r := range tips {
		rest = append(rest, r)
	}
	sort.Strings(rest)
	return append(reasons, rest...)
}

// detached reports commits reachable only from a detached HEAD (lost on removal even
// in a shared object store: nothing references them).
func detached(ctx context.Context, dir string) []string {
	if sym, err := gitx.Run(ctx, dir, "symbolic-ref", "-q", "HEAD"); err == nil && sym != "" {
		return nil
	}
	if n, _ := gitx.Run(ctx, dir, "rev-list", "--count", "HEAD", "--not", "--remotes", "--branches"); n != "" && n != "0" {
		return []string{"detached HEAD has " + n + " commit(s) on no branch or remote"}
	}
	return nil
}

// IgnoredSecrets lists ignored files under dir that look like local secrets,
// skipping the given relative directories (e.g. the workspace dir).
func IgnoredSecrets(ctx context.Context, dir string, skip ...string) []string {
	out, _ := gitx.Run(ctx, dir, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "--no-empty-directory")
	var hits []string
	for _, f := range gitx.Lines(out) {
		f = strings.TrimSuffix(f, "/")
		skipped := false
		for _, s := range skip {
			if f == s || strings.HasPrefix(f, s+"/") {
				skipped = true
			}
		}
		if !skipped && sensitive(f) {
			hits = append(hits, f)
		}
	}
	return hits
}
