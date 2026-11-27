// Package manifest loads, validates and saves .gitworkspace.yaml.
package manifest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// FileName is the manifest file at the umbrella root.
const FileName = ".gitworkspace.yaml"

const (
	LayoutClones     = "clones"
	LayoutSubmodules = "submodules"
	StrategyWorktree = "worktree"
	StrategyClone    = "clone"
	DefaultDir       = "workspace"
	DefaultWTRoot    = "../worktrees/{repo}"
)

// Repo is one sub-repository.
type Repo struct {
	Name        string `yaml:"name" json:"name"`
	Path        string `yaml:"path" json:"path"` // relative to Dir
	URL         string `yaml:"url,omitempty" json:"url"`
	Branch      string `yaml:"branch,omitempty" json:"branch"`
	Default     bool   `yaml:"default,omitempty" json:"default"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// Worktrees configures umbrella worktrees.
type Worktrees struct {
	Strategy string `yaml:"strategy,omitempty" json:"strategy"`
	Root     string `yaml:"root,omitempty" json:"root"`
}

// Manifest is the content of .gitworkspace.yaml.
type Manifest struct {
	Version   int       `yaml:"version" json:"version"`
	Dir       string    `yaml:"dir" json:"dir"`
	Layout    string    `yaml:"layout" json:"layout"`
	Worktrees Worktrees `yaml:"worktrees" json:"worktrees"`
	Repos     []Repo    `yaml:"repos" json:"repos"`
}

// New returns a manifest with defaults.
func New(dir string) *Manifest {
	if dir == "" {
		dir = DefaultDir
	}
	return &Manifest{Version: 1, Dir: dir, Layout: LayoutClones,
		Worktrees: Worktrees{Strategy: StrategyWorktree, Root: DefaultWTRoot}}
}

func (m *Manifest) applyDefaults() {
	if m.Version == 0 {
		m.Version = 1
	}
	if m.Dir == "" {
		m.Dir = DefaultDir
	}
	if m.Layout == "" {
		m.Layout = LayoutClones
	}
	if m.Worktrees.Strategy == "" {
		m.Worktrees.Strategy = StrategyWorktree
	}
	if m.Worktrees.Root == "" {
		m.Worktrees.Root = DefaultWTRoot
	}
	for i := range m.Repos {
		r := &m.Repos[i]
		if r.Branch == "" {
			r.Branch = "main"
		}
		if r.Name == "" {
			r.Name = path.Base(r.Path)
		}
	}
}

// Load reads and validates the manifest at root. In the submodules layout the repo
// list comes from .gitmodules; manifest entries only add metadata (matched by path).
func Load(ctx context.Context, root string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(root, FileName))
	if err != nil {
		return nil, err
	}
	m := &Manifest{}
	if err := yaml.Unmarshal(b, m); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	m.applyDefaults()
	if m.Layout == LayoutSubmodules {
		subs, err := FromGitmodules(ctx, root, m.Dir)
		if err != nil {
			return nil, err
		}
		meta := map[string]Repo{}
		for _, r := range m.Repos {
			meta[r.Path] = r
		}
		for i, s := range subs.Repos {
			if r, ok := meta[s.Path]; ok {
				subs.Repos[i].Default = r.Default
				subs.Repos[i].Description = r.Description
				if r.Name != "" {
					subs.Repos[i].Name = r.Name
				}
			}
		}
		m.Repos = subs.Repos
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// Save writes the manifest to root.
func (m *Manifest) Save(root string) error {
	m.applyDefaults()
	if err := m.Validate(); err != nil {
		return err
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	header := "# git-workspace manifest — https://github.com/Muriano/git-workspace\n"
	return os.WriteFile(filepath.Join(root, FileName), append([]byte(header), b...), 0o644)
}

var (
	nameRe   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	urlRe    = regexp.MustCompile(`^(git@[A-Za-z0-9.-]+:[A-Za-z0-9._/-]+|(https|ssh)://[A-Za-z0-9.@:-]+/[A-Za-z0-9._/~-]+|file:///.+)$`)
	branchRe = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

// Validate rejects anything that could make a path escape the workspace dir or
// feed an unsafe value into git. Paths feed deletions, so this runs on every load.
func (m *Manifest) Validate() error {
	var errs []string
	if err := safeRel(m.Dir); err != nil {
		errs = append(errs, "dir: "+err.Error())
	}
	if m.Layout != LayoutClones && m.Layout != LayoutSubmodules {
		errs = append(errs, "layout must be clones or submodules")
	}
	if m.Worktrees.Strategy != StrategyWorktree && m.Worktrees.Strategy != StrategyClone {
		errs = append(errs, "worktrees.strategy must be worktree or clone")
	}
	if err := safeWTRoot(m.Worktrees.Root); err != nil {
		errs = append(errs, "worktrees.root: "+err.Error())
	}
	names := map[string]bool{}
	paths := make([]string, 0, len(m.Repos))
	for _, r := range m.Repos {
		id := r.Name
		if !nameRe.MatchString(r.Name) {
			errs = append(errs, fmt.Sprintf("repo %q: invalid name", r.Name))
		}
		if names[r.Name] {
			errs = append(errs, fmt.Sprintf("repo %q: duplicate name", id))
		}
		names[r.Name] = true
		if err := safeRel(r.Path); err != nil {
			errs = append(errs, fmt.Sprintf("repo %q: path: %v", id, err))
		}
		if r.URL != "" && !urlRe.MatchString(r.URL) {
			errs = append(errs, fmt.Sprintf("repo %q: unsupported url %q", id, r.URL))
		}
		if r.URL == "" && m.Layout == LayoutClones {
			errs = append(errs, fmt.Sprintf("repo %q: url is required", id))
		}
		if !ValidBranch(r.Branch) {
			errs = append(errs, fmt.Sprintf("repo %q: invalid branch %q", id, r.Branch))
		}
		paths = append(paths, path.Clean(r.Path))
	}
	sort.Strings(paths)
	for i := 1; i < len(paths); i++ {
		if paths[i] == paths[i-1] || strings.HasPrefix(paths[i], paths[i-1]+"/") {
			errs = append(errs, fmt.Sprintf("paths overlap: %q and %q", paths[i-1], paths[i]))
		}
	}
	if len(errs) > 0 {
		return errors.New("invalid manifest:\n  " + strings.Join(errs, "\n  "))
	}
	return nil
}

// ValidBranch mirrors the subset of git check-ref-format we accept.
func ValidBranch(b string) bool {
	return b != "" && branchRe.MatchString(b) && !strings.HasPrefix(b, "-") && !strings.HasPrefix(b, "/") &&
		!strings.HasSuffix(b, "/") && !strings.HasSuffix(b, ".lock") && !strings.Contains(b, "..") &&
		!strings.Contains(b, "//") && !strings.HasSuffix(b, ".")
}

func safeRel(p string) error {
	if p == "" {
		return errors.New("empty")
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || strings.Contains(p, `\`) {
		return errors.New("must be relative")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." || seg == "" || seg == ".git" || strings.HasPrefix(seg, "-") {
			return fmt.Errorf("invalid segment %q", seg)
		}
	}
	return nil
}

// RepoDir is the absolute directory of r under an umbrella checkout.
func (m *Manifest) RepoDir(checkout string, r Repo) string {
	return filepath.Join(checkout, filepath.FromSlash(m.Dir), filepath.FromSlash(r.Path))
}

// Find returns the repo with that name, or an error listing valid names.
func (m *Manifest) Find(name string) (Repo, error) {
	for _, r := range m.Repos {
		if r.Name == name {
			return r, nil
		}
	}
	return Repo{}, fmt.Errorf("unknown repo %q (known: %s)", name, strings.Join(m.Names(), ", "))
}

// Names lists repo names in manifest order.
func (m *Manifest) Names() []string {
	out := make([]string, len(m.Repos))
	for i, r := range m.Repos {
		out[i] = r.Name
	}
	return out
}

// FindRoot walks up from dir to the nearest directory holding the manifest.
func FindRoot(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(d, FileName)); err == nil {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no %s found from %s upwards (run `git workspace init`)", FileName, dir)
		}
		d = parent
	}
}

// safeWTRoot allows a root next to the umbrella: exactly one leading "../" and then
// plain segments ("{repo}" allowed). The manifest is versioned, so it must not be
// able to send worktrees to arbitrary places (e.g. an editor's plugin folder).
func safeWTRoot(p string) error {
	rest, ok := strings.CutPrefix(p, "../")
	if !ok {
		return fmt.Errorf("must start with ../ (outside the umbrella, whose tree comes from the repo), e.g. %s", DefaultWTRoot)
	}
	if rest == "" {
		return errors.New("empty")
	}
	if err := safeRel(strings.ReplaceAll(rest, "{repo}", "repo")); err != nil {
		return fmt.Errorf("%w (allowed: [../]dir/... , e.g. %s)", err, DefaultWTRoot)
	}
	for _, seg := range strings.Split(rest, "/") {
		if strings.HasPrefix(seg, ".") {
			return fmt.Errorf("hidden segment %q not allowed", seg)
		}
	}
	return nil
}
