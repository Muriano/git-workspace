package manifest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
)

// Import formats.
const (
	ImportGitmodules     = "gitmodules"
	ImportWorkspaceRepos = "workspace.repos"
	ImportReposTxt       = "repos.txt"
	ImportWorkspaceJSON  = "workspace.json"
)

// DetectImport returns the first known format present at root, or "".
func DetectImport(root string) string {
	for _, f := range []struct{ file, kind string }{
		{".gitmodules", ImportGitmodules},
		{"workspace.repos", ImportWorkspaceRepos},
		{"workspace.json", ImportWorkspaceJSON},
		{"repos.txt", ImportReposTxt},
	} {
		if st, err := os.Stat(filepath.Join(root, f.file)); err == nil && st.Size() > 0 {
			return f.kind
		}
	}
	return ""
}

// Import builds a manifest from an existing umbrella format. dir is the desired
// workspace dir ("" = infer from the repo paths). urlPrefix is used by repos.txt,
// which only stores names (e.g. "git@github.com:org/").
func Import(ctx context.Context, root, kind, dir, urlPrefix string) (*Manifest, error) {
	switch kind {
	case ImportGitmodules:
		m, err := FromGitmodules(ctx, root, dir)
		if err != nil {
			return nil, err
		}
		m.Layout = LayoutSubmodules
		return m, nil
	case ImportWorkspaceRepos:
		return fromWorkspaceRepos(root, dir)
	case ImportWorkspaceJSON:
		return fromWorkspaceJSON(root, dir)
	case ImportReposTxt:
		return fromReposTxt(root, dir, urlPrefix)
	}
	return nil, fmt.Errorf("unknown import format %q", kind)
}

type rawRepo struct {
	full, url, branch, name, desc string
}

// build splits full paths into dir + relative path. All paths must share dir.
func build(dir string, raws []rawRepo) (*Manifest, error) {
	if dir == "" {
		dir = DefaultDir
		if len(raws) > 0 {
			first := strings.SplitN(path.Clean(raws[0].full), "/", 2)
			if len(first) == 2 {
				dir = first[0]
			}
		}
	}
	m := New(dir)
	for _, r := range raws {
		full := path.Clean(r.full)
		rel := strings.TrimPrefix(full, dir+"/")
		if rel == full {
			return nil, fmt.Errorf("repo path %q is not under %q; pass --dir", full, dir)
		}
		name := r.name
		if name == "" {
			name = path.Base(rel)
		}
		branch := r.branch
		if branch == "" {
			branch = "main"
		}
		m.Repos = append(m.Repos, Repo{Name: name, Path: rel, URL: r.url, Branch: branch, Default: true, Description: r.desc})
	}
	m.applyDefaults()
	return m, m.Validate()
}

// FromGitmodules reads .gitmodules at root.
func FromGitmodules(ctx context.Context, root, dir string) (*Manifest, error) {
	if _, err := os.Stat(filepath.Join(root, ".gitmodules")); err != nil {
		return build(dir, nil)
	}
	out, err := gitx.Run(ctx, root, "config", "-f", ".gitmodules", "--get-regexp", `^submodule\..*\.(path|url|branch)$`)
	if err != nil && out == "" {
		return build(dir, nil)
	}
	byName := map[string]*rawRepo{}
	var order []string
	for _, l := range gitx.Lines(out) {
		k, v, _ := strings.Cut(l, " ")
		k = strings.TrimPrefix(k, "submodule.")
		i := strings.LastIndex(k, ".")
		name, field := k[:i], k[i+1:]
		r, ok := byName[name]
		if !ok {
			r = &rawRepo{}
			byName[name] = r
			order = append(order, name)
		}
		switch field {
		case "path":
			r.full = v
		case "url":
			r.url = v
		case "branch":
			r.branch = v
		}
	}
	raws := make([]rawRepo, 0, len(order))
	for _, n := range order {
		raws = append(raws, *byName[n])
	}
	return build(dir, raws)
}

// fromWorkspaceRepos parses "<path> <url> <branch>" lines (ai-platform-workspace).
func fromWorkspaceRepos(root, dir string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(root, "workspace.repos"))
	if err != nil {
		return nil, err
	}
	var raws []rawRepo
	for n, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) < 2 {
			return nil, fmt.Errorf("workspace.repos:%d: want <path> <url> [branch]", n+1)
		}
		r := rawRepo{full: f[0], url: f[1]}
		if len(f) > 2 {
			r.branch = f[2]
		}
		raws = append(raws, r)
	}
	return build(dir, raws)
}

// fromReposTxt parses "<name> [branch]" lines (overmind-swarm).
func fromReposTxt(root, dir, urlPrefix string) (*Manifest, error) {
	if urlPrefix == "" {
		return nil, fmt.Errorf("repos.txt only stores names: pass --url-prefix (e.g. git@github.com:org/)")
	}
	if dir == "" {
		dir = DefaultDir
	}
	b, err := os.ReadFile(filepath.Join(root, "repos.txt"))
	if err != nil {
		return nil, err
	}
	var raws []rawRepo
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		r := rawRepo{full: dir + "/" + f[0], url: urlPrefix + f[0] + ".git", name: f[0]}
		if len(f) > 1 {
			r.branch = f[1]
		}
		raws = append(raws, r)
	}
	return build(dir, raws)
}

// fromWorkspaceJSON parses workspace.json (lamadrigueradeltejon-workspace).
func fromWorkspaceJSON(root, dir string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(root, "workspace.json"))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Repositories []struct {
			ID, Name, Role, Git, DefaultBranch, Path string
		} `json:"repositories"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("workspace.json: %w", err)
	}
	var raws []rawRepo
	for _, r := range doc.Repositories {
		name := r.ID
		if name == "" {
			name = r.Name
		}
		raws = append(raws, rawRepo{full: r.Path, url: r.Git, branch: r.DefaultBranch, name: name, desc: r.Role})
	}
	return build(dir, raws)
}
