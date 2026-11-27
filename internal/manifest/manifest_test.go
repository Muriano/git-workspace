package manifest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func valid() *Manifest {
	m := New("")
	m.Repos = []Repo{{Name: "a", Path: "a", URL: "git@github.com:o/a.git", Branch: "main"}}
	return m
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(m *Manifest){
		"dotdot":      func(m *Manifest) { m.Repos[0].Path = "../evil" },
		"abs":         func(m *Manifest) { m.Repos[0].Path = "/etc" },
		"dir escape":  func(m *Manifest) { m.Dir = "../x" },
		"git seg":     func(m *Manifest) { m.Repos[0].Path = "a/.git" },
		"dash":        func(m *Manifest) { m.Repos[0].Path = "-rf" },
		"url scheme":  func(m *Manifest) { m.Repos[0].URL = "ext::sh -c touch% /tmp/pwn" },
		"branch":      func(m *Manifest) { m.Repos[0].Branch = "--upload-pack=x" },
		"branch dots": func(m *Manifest) { m.Repos[0].Branch = "a..b" },
		"dup name": func(m *Manifest) {
			m.Repos = append(m.Repos, Repo{Name: "a", Path: "b", URL: "git@github.com:o/b.git", Branch: "main"})
		},
		"overlap": func(m *Manifest) {
			m.Repos = append(m.Repos, Repo{Name: "b", Path: "a/b", URL: "git@github.com:o/b.git", Branch: "main"})
		},
		"layout": func(m *Manifest) { m.Layout = "monorepo" },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			m := valid()
			mut(m)
			if err := m.Validate(); err == nil {
				t.Fatal("want error")
			}
		})
	}
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	m := valid()
	m.Repos = append(m.Repos, Repo{Name: "bot", Path: "bots/bot", URL: "https://github.com/o/bot.git"})
	if err := m.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Repos) != 2 || got.Repos[1].Branch != "main" || got.Worktrees.Strategy != StrategyWorktree {
		t.Fatalf("unexpected %+v", got)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestImporters(t *testing.T) {
	ctx := context.Background()
	t.Run("workspace.repos", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "workspace.repos", "# c\nworkspace/a git@github.com:o/a.git main\nworkspace/bots/b https://github.com/o/b.git develop\n")
		m, err := Import(ctx, d, DetectImport(d), "", "")
		if err != nil {
			t.Fatal(err)
		}
		if m.Dir != "workspace" || m.Repos[1].Path != "bots/b" || m.Repos[1].Branch != "develop" {
			t.Fatalf("%+v", m)
		}
	})
	t.Run("workspace.json", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "workspace.json", `{"repositories":[{"id":"web","git":"git@github.com:o/web.git","defaultBranch":"main","path":"repos/web","role":"Web"}]}`)
		m, err := Import(ctx, d, ImportWorkspaceJSON, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if m.Dir != "repos" || m.Repos[0].Name != "web" || m.Repos[0].Description != "Web" {
			t.Fatalf("%+v", m)
		}
	})
	t.Run("repos.txt", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "repos.txt", "# c\nalpha\nbeta develop\n")
		if _, err := Import(ctx, d, ImportReposTxt, "", ""); err == nil || !strings.Contains(err.Error(), "url-prefix") {
			t.Fatalf("want url-prefix error, got %v", err)
		}
		m, err := Import(ctx, d, ImportReposTxt, "", "git@github.com:o/")
		if err != nil {
			t.Fatal(err)
		}
		if m.Repos[1].URL != "git@github.com:o/beta.git" || m.Repos[1].Branch != "develop" {
			t.Fatalf("%+v", m)
		}
	})
	t.Run("gitmodules", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, ".gitmodules", "[submodule \"workspace/agents/x\"]\n\tpath = workspace/agents/x\n\turl = git@github.com:o/x.git\n\tbranch = main\n")
		m, err := Import(ctx, d, ImportGitmodules, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if m.Layout != LayoutSubmodules || m.Repos[0].Path != "agents/x" {
			t.Fatalf("%+v", m)
		}
	})
	t.Run("path outside dir", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "workspace.repos", "workspace/a git@github.com:o/a.git main\nother/b git@github.com:o/b.git main\n")
		if _, err := Import(ctx, d, ImportWorkspaceRepos, "", ""); err == nil {
			t.Fatal("want error")
		}
	})
}

func TestWorktreeRoot(t *testing.T) {
	for root, ok := range map[string]bool{
		"../worktrees/{repo}": true, "wt": false, "../wt/{repo}/x": true,
		"/abs": false, "../../x": false, "../.vim/x": false, "a/../b": false, "": false,
	} {
		m := valid()
		m.Worktrees.Root = root
		if err := m.Validate(); (err == nil) != ok {
			t.Errorf("root %q: valid=%v want %v (%v)", root, err == nil, ok, err)
		}
	}
}
