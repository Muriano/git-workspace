// Package testutil builds throwaway git fixtures (bare remotes on file://, no network).
package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Git runs git in dir and fails the test on error.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=file", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=protocol.file.allow", "GIT_CONFIG_VALUE_0=always")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s (in %s): %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Isolate makes git in this process ignore the user's config (call from TestMain or each test).
func Isolate(t testing.TB) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")
}

// Dir returns a fresh temp dir with symlinks resolved (macOS /var -> /private/var).
func Dir(t testing.TB) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Remote creates a bare repo `name.git` under base with one commit on main and
// returns its file:// URL.
func Remote(t testing.TB, base, name string) string {
	t.Helper()
	bare := filepath.Join(base, "remotes", name+".git")
	Git(t, base, "init", "--quiet", "--bare", "-b", "main", bare)
	seed := filepath.Join(base, "seed", name)
	Git(t, base, "clone", "--quiet", "file://"+bare, seed)
	Write(t, filepath.Join(seed, "README.md"), name+"\n")
	Git(t, seed, "add", ".")
	Git(t, seed, "commit", "--quiet", "-m", "init "+name)
	Git(t, seed, "push", "--quiet", "origin", "HEAD:main")
	return "file://" + bare
}

// Push adds a commit to the remote's main through the seed clone.
func Push(t testing.TB, base, name, file string) {
	t.Helper()
	seed := filepath.Join(base, "seed", name)
	Git(t, seed, "pull", "--quiet", "--ff-only", "origin", "main")
	Write(t, filepath.Join(seed, file), file+"\n")
	Git(t, seed, "add", ".")
	Git(t, seed, "commit", "--quiet", "-m", "add "+file)
	Git(t, seed, "push", "--quiet", "origin", "HEAD:main")
}

// Commit writes file in dir and commits it.
func Commit(t testing.TB, dir, file string) {
	t.Helper()
	Write(t, filepath.Join(dir, file), file+"\n")
	Git(t, dir, "add", ".")
	Git(t, dir, "commit", "--quiet", "-m", "add "+file)
}

// Write writes content to path, creating parents.
func Write(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Ok reports whether git exits 0.
func Ok(dir string, args ...string) bool {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return cmd.Run() == nil
}
