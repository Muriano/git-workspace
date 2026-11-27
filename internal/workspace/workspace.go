// Package workspace implements the umbrella operations on top of gitx.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/manifest"
	"github.com/Muriano/git-workspace/internal/materialize"
	"github.com/Muriano/git-workspace/internal/safety"
	"github.com/Muriano/git-workspace/internal/state"
)

// WS is an opened umbrella checkout (main checkout or a linked worktree).
type WS struct {
	Root    string // this checkout of the umbrella
	Main    string // the umbrella's main checkout
	IsMain  bool
	M       *manifest.Manifest
	St      *state.State
	Jobs    int
	Offline bool
}

// DefaultJobs is the default parallelism.
// Capped at 8: most operations open a connection to the git host.
func DefaultJobs() int { return min(8, runtime.GOMAXPROCS(0)*2) }

// Open finds the umbrella from cwd (walking up, so it works from inside a sub-repo).
func Open(ctx context.Context, cwd string) (*WS, error) {
	root, err := manifest.FindRoot(cwd)
	if err != nil {
		return nil, err
	}
	m, err := manifest.Load(ctx, root)
	if err != nil {
		return nil, err
	}
	return OpenAt(ctx, root, m)
}

// OpenAt opens a known root with an already-loaded manifest.
func OpenAt(ctx context.Context, root string, m *manifest.Manifest) (*WS, error) {
	wts, err := gitx.Worktrees(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("%s is not a git repository: %w", root, err)
	}
	st, err := state.Load(ctx, root)
	if err != nil {
		return nil, err
	}
	w := &WS{Root: root, Main: wts[0].Path, M: m, St: st, Jobs: DefaultJobs()}
	w.IsMain = same(root, w.Main)
	return w, nil
}

func same(a, b string) bool {
	ai, err1 := os.Stat(a)
	bi, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ai, bi)
}

// Dir is where repo r lives in this checkout.
func (w *WS) Dir(r manifest.Repo) string { return w.M.RepoDir(w.Root, r) }

// MainDir is where repo r lives in the umbrella's main checkout.
func (w *WS) MainDir(r manifest.Repo) string { return w.M.RepoDir(w.Main, r) }

// Present reports whether r is checked out here.
func (w *WS) Present(ctx context.Context, r manifest.Repo) bool {
	return Contained(w.Root, w.Dir(r)) == nil && gitx.IsRepo(ctx, w.Dir(r))
}

// Contained refuses a path that is not strictly under root or that crosses a
// symlink below root. Manifests come from cloned repos: a committed symlink such as
// workspace -> .. must never let a clone or a removal reach outside the checkout.
func Contained(root, p string) error {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%s is not inside %s", p, root)
	}
	cur := root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing %s: %s is a symlink", p, cur)
		}
	}
	return nil
}

// Resolve picks the repos an operation acts on: --only names, else the selection,
// else whatever is checked out.
func (w *WS) Resolve(ctx context.Context, only []string) ([]manifest.Repo, error) {
	names := only
	if len(names) == 0 {
		names = w.St.Selected
	}
	if len(names) == 0 {
		var out []manifest.Repo
		for _, r := range w.M.Repos {
			if w.Present(ctx, r) {
				out = append(out, r)
			}
		}
		return out, nil
	}
	out := make([]manifest.Repo, 0, len(names))
	for _, n := range names {
		r, err := w.M.Find(n)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// CurrentBranch returns the checked-out branch of dir, or "" when detached.
func CurrentBranch(ctx context.Context, dir string) string {
	b, _ := gitx.Run(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	return b
}

// DefaultBranch guesses the default branch of the repo at dir.
func DefaultBranch(ctx context.Context, dir string) string {
	if h, err := gitx.Run(ctx, dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && h != "" {
		return strings.TrimPrefix(h, "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if gitx.HasRef(ctx, dir, "refs/heads/"+b) || gitx.HasRef(ctx, dir, "refs/remotes/origin/"+b) {
			return b
		}
	}
	return "main"
}

// ---------------------------------------------------------------- status

// RepoStatus is the honest state of one sub-repo checkout.
type RepoStatus struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Present  bool   `json:"present"`
	Selected bool   `json:"selected"`
	Kind     string `json:"kind,omitempty"` // clone | worktree | submodule
	Base     string `json:"base"`
	Branch   string `json:"branch,omitempty"`
	Detached bool   `json:"detached"`
	Head     string `json:"head,omitempty"`
	Dirty    int    `json:"dirty"`
	Ahead    int    `json:"ahead"`  // vs origin/<base>
	Behind   int    `json:"behind"` // vs origin/<base>
	Pinned   string `json:"pinned,omitempty"`
	Drift    bool   `json:"pointer_drift,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Status reads every repo of the manifest (or only the named ones) in parallel.
func (w *WS) Status(ctx context.Context, only []string) ([]RepoStatus, error) {
	repos := w.M.Repos
	if len(only) > 0 {
		var err error
		if repos, err = w.Resolve(ctx, only); err != nil {
			return nil, err
		}
	}
	pins := map[string]string{}
	if w.M.Layout == manifest.LayoutSubmodules {
		out, _ := gitx.Run(ctx, w.Root, "ls-files", "--stage", "--", w.M.Dir)
		for _, l := range gitx.Lines(out) {
			meta, p, _ := strings.Cut(l, "\t")
			if f := strings.Fields(meta); len(f) >= 2 && f[0] == "160000" {
				pins[p] = f[1]
			}
		}
	}
	return gitx.Parallel(w.Jobs, len(repos), func(i int) RepoStatus {
		r := repos[i]
		rs := RepoStatus{Name: r.Name, Path: filepath.ToSlash(filepath.Join(w.M.Dir, r.Path)), Base: r.Branch,
			Selected: slices.Contains(w.St.Selected, r.Name)}
		rs.Pinned = pins[rs.Path]
		dir := w.Dir(r)
		if !gitx.IsRepo(ctx, dir) {
			return rs
		}
		rs.Present = true
		rs.Kind = materialize.Kind(ctx, dir)
		st, err := gitx.ReadStatus(ctx, dir)
		if err != nil {
			rs.Error = err.Error()
			return rs
		}
		rs.Branch, rs.Detached, rs.Dirty = st.Branch, st.Detached, st.Dirty
		if len(st.Head) >= 12 {
			rs.Head = st.Head[:12]
		}
		if rs.Pinned != "" && st.Head != "" && rs.Pinned != st.Head {
			rs.Drift = true
		}
		if len(rs.Pinned) >= 12 {
			rs.Pinned = rs.Pinned[:12]
		}
		if gitx.HasRef(ctx, dir, "refs/remotes/origin/"+r.Branch) && st.Head != "" {
			rs.Ahead, rs.Behind, _ = gitx.AheadBehind(ctx, dir, "origin/"+r.Branch, "HEAD")
		}
		return rs
	}), nil
}

// Orphans lists git checkouts under the workspace dir that the manifest doesn't know.
func (w *WS) Orphans() []string {
	base := filepath.Join(w.Root, filepath.FromSlash(w.M.Dir))
	known := map[string]bool{}
	for _, r := range w.M.Repos {
		known[filepath.Clean(w.Dir(r))] = true
	}
	var out []string
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == base {
			return nil
		}
		if known[filepath.Clean(p)] {
			return filepath.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			rel, _ := filepath.Rel(w.Root, p)
			out = append(out, filepath.ToSlash(rel))
			return filepath.SkipDir
		}
		if strings.Count(strings.TrimPrefix(p, base), string(os.PathSeparator)) >= 4 {
			return filepath.SkipDir
		}
		return nil
	})
	return out
}

// ---------------------------------------------------------------- materialize

// Materialize checks r out in this checkout. In a linked worktree the sub-repo comes
// from the main checkout's clone (cloned there first if needed) using strategy.
func (w *WS) Materialize(ctx context.Context, r manifest.Repo, strategy string) (string, error) {
	dest := w.Dir(r)
	if err := Contained(w.Root, dest); err != nil {
		return "", err
	}
	if gitx.IsRepo(ctx, dest) {
		return "present", nil
	}
	if w.IsMain {
		return w.materializeMain(ctx, r)
	}
	main := *w
	main.Root, main.IsMain = w.Main, true
	if _, err := main.Materialize(ctx, r, strategy); err != nil {
		return "", fmt.Errorf("prepare main clone: %w", err)
	}
	if strategy == "" {
		strategy = w.M.Worktrees.Strategy
	}
	spec := materialize.Spec{Source: w.MainDir(r), Dest: dest, URL: r.URL, Base: r.Branch, Branch: CurrentBranch(ctx, w.Root)}
	if spec.URL == "" {
		spec.URL, _ = gitx.Run(ctx, spec.Source, "remote", "get-url", "origin")
	}
	if strategy == manifest.StrategyClone {
		return "cloned (local)", materialize.Clone(ctx, spec)
	}
	return "worktree", materialize.Worktree(ctx, spec)
}

// submoduleMu serializes `git submodule update` on one umbrella (.git/config.lock).
var submoduleMu sync.Mutex

func (w *WS) materializeMain(ctx context.Context, r manifest.Repo) (string, error) {
	dest := w.Dir(r)
	if w.M.Layout == manifest.LayoutSubmodules {
		submoduleMu.Lock()
		defer submoduleMu.Unlock()
		rel := filepath.ToSlash(filepath.Join(w.M.Dir, r.Path))
		_, err := gitx.Run(ctx, w.Root, "submodule", "update", "--init", "--recursive", "--", rel)
		return "submodule init", err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	if ents, _ := os.ReadDir(dest); len(ents) > 0 {
		return "", fmt.Errorf("%s exists, is not empty and is not a git repository", dest)
	}
	_, err := gitx.Run(ctx, w.Root, "clone", "--quiet", "--recurse-submodules", "--branch", r.Branch, "--", r.URL, dest)
	return "cloned", err
}

// ---------------------------------------------------------------- remove

// ErrBlocked means unsaved work prevents a removal.
var ErrBlocked = errors.New("unsaved work")

// Remove deletes r's checkout here after the unsaved-work check (skipped with force).
func (w *WS) Remove(ctx context.Context, r manifest.Repo, force bool) ([]string, error) {
	return RemoveDir(ctx, w.Root, w.Dir(r), w.M.Layout == manifest.LayoutSubmodules && w.IsMain, force, w.Offline)
}

// RemoveDir removes one sub-repo checkout at dir. umbrella is the checkout holding it.
func RemoveDir(ctx context.Context, umbrella, dir string, submodule, force, offline bool) ([]string, error) {
	if err := Contained(umbrella, dir); err != nil {
		return []string{err.Error()}, err
	}
	if _, err := os.Stat(dir); err != nil {
		return nil, nil
	}
	kind := materialize.Kind(ctx, dir)
	if kind != "worktree" {
		if linked := LinkedWorktrees(ctx, dir); len(linked) > 0 {
			return []string{fmt.Sprintf("other checkouts are worktrees of this clone (remove them first): %s", strings.Join(linked, ", "))}, ErrBlocked
		}
	}
	reasons := safety.Check(ctx, dir, safety.Options{SharedStore: kind == "worktree", Offline: offline})
	if len(reasons) > 0 && !force {
		return reasons, ErrBlocked
	}
	switch {
	case kind == "worktree":
		common, err := gitx.CommonDir(ctx, dir)
		if err != nil {
			return reasons, err
		}
		args := []string{"--git-dir=" + common, "worktree", "remove"}
		if force {
			args = append(args, "--force", "--force")
		}
		if _, err = gitx.Run(ctx, filepath.Dir(dir), append(args, dir)...); err != nil {
			return reasons, err
		}
		return reasons, keepGitlinkDir(ctx, umbrella, dir)
	case submodule && kind == "submodule":
		rel, _ := filepath.Rel(umbrella, dir)
		args := []string{"submodule", "deinit", "--quiet"}
		if force {
			args = append(args, "--force")
		}
		_, err := gitx.Run(ctx, umbrella, append(args, "--", filepath.ToSlash(rel))...)
		return reasons, err
	default:
		if err := os.RemoveAll(dir); err != nil {
			return reasons, err
		}
		return reasons, keepGitlinkDir(ctx, umbrella, dir)
	}
}

// keepGitlinkDir recreates the empty directory git expects for an unpopulated
// submodule, so removing a checkout never shows up as a deleted gitlink.
func keepGitlinkDir(ctx context.Context, umbrella, dir string) error {
	rel, err := filepath.Rel(umbrella, dir)
	if err != nil {
		return nil
	}
	out, _ := gitx.Run(ctx, umbrella, "ls-files", "--stage", "--", filepath.ToSlash(rel))
	if strings.HasPrefix(out, "160000 ") {
		return os.MkdirAll(dir, 0o755)
	}
	return nil
}

// Unsaved runs the unsaved-work check with the options that fit dir's kind.
func Unsaved(ctx context.Context, dir string, offline bool) []string {
	return safety.Check(ctx, dir, safety.Options{SharedStore: materialize.Kind(ctx, dir) == "worktree", Offline: offline})
}

// LinkedWorktrees lists live worktrees of the repo at dir other than dir itself.
func LinkedWorktrees(ctx context.Context, dir string) []string {
	wts, err := gitx.Worktrees(ctx, dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, t := range wts {
		if !t.Prunable && !t.Bare && !same(t.Path, dir) {
			out = append(out, t.Path)
		}
	}
	return out
}
