// Package gitx runs git without a shell and parses its porcelain output.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// Error carries the failed git invocation and its stderr.
type Error struct {
	Dir    string
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

func (e *Error) Unwrap() error { return e.Err }

// Run executes git in dir and returns trimmed stdout.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0")
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return strings.TrimRight(out.String(), "\n"), &Error{Dir: dir, Args: args, Stderr: errb.String(), Err: err}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// Ok reports whether git exits 0 (for predicates like show-ref --verify).
func Ok(ctx context.Context, dir string, args ...string) bool {
	_, err := Run(ctx, dir, args...)
	return err == nil
}

// Lines splits output into non-empty lines.
func Lines(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Parallel runs fn over n items with at most jobs goroutines; results keep input order.
func Parallel[T any](jobs, n int, fn func(i int) T) []T {
	if jobs < 1 {
		jobs = 1
	}
	res := make([]T, n)
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			res[i] = fn(i)
		}(i)
	}
	wg.Wait()
	return res
}

// IsRepo reports whether dir is the top of a git work tree.
func IsRepo(ctx context.Context, dir string) bool {
	if _, err := os.Stat(dir); err != nil {
		return false
	}
	top, err := Run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	return sameDir(top, dir)
}

func sameDir(a, b string) bool {
	ai, err1 := os.Stat(a)
	bi, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ai, bi)
}

// Status is the state of one working tree, from a single `git status` call.
type Status struct {
	Branch   string `json:"branch,omitempty"` // empty when detached
	Detached bool   `json:"detached"`
	Head     string `json:"head,omitempty"`
	Dirty    int    `json:"dirty"` // changed + untracked entries
}

// ReadStatus parses `git status --porcelain=v2 --branch`.
func ReadStatus(ctx context.Context, dir string) (Status, error) {
	out, err := Run(ctx, dir, "status", "--porcelain=v2", "--branch", "--ignore-submodules=dirty")
	if err != nil {
		return Status{}, err
	}
	return ParseStatus(out), nil
}

// ParseStatus parses porcelain v2 output.
func ParseStatus(out string) Status {
	var s Status
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "# branch.oid "):
			s.Head = strings.TrimPrefix(l, "# branch.oid ")
			if s.Head == "(initial)" {
				s.Head = ""
			}
		case strings.HasPrefix(l, "# branch.head "):
			h := strings.TrimPrefix(l, "# branch.head ")
			if h == "(detached)" {
				s.Detached = true
			} else {
				s.Branch = h
			}
		case l == "" || strings.HasPrefix(l, "#"):
		default:
			s.Dirty++
		}
	}
	return s
}

// AheadBehind counts commits of `local` not in `base` (ahead) and vice versa (behind).
func AheadBehind(ctx context.Context, dir, base, local string) (ahead, behind int, err error) {
	out, err := Run(ctx, dir, "rev-list", "--left-right", "--count", base+"..."+local)
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return 0, 0, errors.New("unexpected rev-list output: " + out)
	}
	behind, _ = strconv.Atoi(f[0])
	ahead, _ = strconv.Atoi(f[1])
	return ahead, behind, nil
}

// HasRef reports whether a fully-qualified ref exists.
func HasRef(ctx context.Context, dir, ref string) bool {
	return Ok(ctx, dir, "show-ref", "--verify", "--quiet", ref)
}

// Worktree is one entry of `git worktree list --porcelain`.
type Worktree struct {
	Path     string `json:"path"`
	Branch   string `json:"branch,omitempty"`
	Head     string `json:"head,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Prunable bool   `json:"prunable,omitempty"` // directory is gone; git will prune it
}

// Worktrees lists the worktrees of the repository containing dir.
func Worktrees(ctx context.Context, dir string) ([]Worktree, error) {
	out, err := Run(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var res []Worktree
	var cur *Worktree
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "worktree "):
			res = append(res, Worktree{Path: strings.TrimPrefix(l, "worktree ")})
			cur = &res[len(res)-1]
		case cur == nil:
		case strings.HasPrefix(l, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(l, "branch "), "refs/heads/")
		case strings.HasPrefix(l, "HEAD "):
			cur.Head = strings.TrimPrefix(l, "HEAD ")
		case l == "bare":
			cur.Bare = true
		case strings.HasPrefix(l, "prunable"):
			cur.Prunable = true
		}
	}
	return res, nil
}

// CommonDir returns the absolute common git dir (shared by all worktrees).
func CommonDir(ctx context.Context, dir string) (string, error) {
	return Run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// GitDir returns the absolute per-worktree git dir.
func GitDir(ctx context.Context, dir string) (string, error) {
	return Run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-dir")
}
