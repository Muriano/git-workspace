package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/manifest"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

var initOpts struct {
	dir, layout, strategy, importKind, urlPrefix string
	repos                                        []string
	noClone                                      bool
}

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Create the manifest in the current repo (or import an existing umbrella format)",
	Long: `Create .gitworkspace.yaml at the root of the current git repository.

--import auto detects .gitmodules, workspace.repos, workspace.json or repos.txt and
converts it. Then the selected repos are cloned into the workspace dir (default
"workspace", ignored by git in the clones layout).`,
	Example: `  git workspace init
  git workspace init --dir repos --repos api,web
  git workspace init --import auto
  git workspace init --import repos.txt --url-prefix git@github.com:org/`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		cwd, _ := os.Getwd()
		root, err := gitx.Run(ctx, cwd, "rev-parse", "--show-toplevel")
		if err != nil {
			return fmt.Errorf("not inside a git repository (run `git init` first)")
		}
		if _, err := os.Stat(filepath.Join(root, manifest.FileName)); err == nil {
			return fmt.Errorf("%s already exists in %s", manifest.FileName, root)
		}
		kind := initOpts.importKind
		if kind == "auto" {
			kind = manifest.DetectImport(root)
		}
		var m *manifest.Manifest
		if kind == "" || kind == "none" {
			m = manifest.New(initOpts.dir)
			kind = ""
			if initOpts.layout != "" {
				m.Layout = initOpts.layout
			}
		} else if m, err = manifest.Import(ctx, root, kind, initOpts.dir, initOpts.urlPrefix); err != nil {
			return err
		}
		if initOpts.strategy != "" {
			m.Worktrees.Strategy = initOpts.strategy
		}
		if err := m.Save(root); err != nil {
			return err
		}
		ignored := false
		if m.Layout == manifest.LayoutClones {
			if ignored, err = ensureIgnored(root, m.Dir); err != nil {
				return err
			}
		}
		w, err := workspace.OpenAt(ctx, root, m)
		if err != nil {
			return err
		}
		w.Jobs, w.Offline = flagJobs, flagOffline
		names := splitList(initOpts.repos)
		if len(names) == 0 {
			for _, r := range m.Repos {
				if r.Default {
					names = append(names, r.Name)
				}
			}
		}
		results, failed := materializeAll(cmd, w, names, "", initOpts.noClone)
		if err := w.St.Save(ctx, root); err != nil {
			return err
		}
		out := map[string]any{"root": root, "manifest": manifest.FileName, "imported_from": kind,
			"layout": m.Layout, "dir": m.Dir, "gitignore_updated": ignored, "repos": results}
		err = emit(cmd, out, func(o io.Writer) {
			fmt.Fprintf(o, "created %s (layout %s, dir %s/)", manifest.FileName, m.Layout, m.Dir)
			if kind != "" {
				fmt.Fprintf(o, " imported from %s", kind)
			}
			fmt.Fprintln(o)
			printMaterialized(o, results)
			fmt.Fprintln(o, color(cDim, "next: commit "+manifest.FileName+" (and .gitignore), then `git workspace status`"))
		})
		if err == nil && failed > 0 {
			return partial(fmt.Sprintf("%d repo(s) failed", failed))
		}
		return err
	},
}

func init() {
	f := initCmd.Flags()
	f.StringVar(&initOpts.dir, "dir", "", "folder that holds the sub-repos (default \"workspace\")")
	f.StringVar(&initOpts.layout, "layout", "", "clones|submodules (new manifests; default clones)")
	f.StringVar(&initOpts.strategy, "strategy", "", "worktree|clone: how sub-repos are created in umbrella worktrees")
	f.StringVar(&initOpts.importKind, "import", "none", "none|auto|gitmodules|workspace.repos|workspace.json|repos.txt")
	f.StringVar(&initOpts.urlPrefix, "url-prefix", "", "URL prefix for repos.txt names, e.g. git@github.com:org/")
	f.StringSliceVar(&initOpts.repos, "repos", nil, "repos to materialize now (default: those marked default)")
	f.BoolVar(&initOpts.noClone, "no-clone", false, "write the manifest only")
	rootCmd.AddCommand(initCmd)
}

// ensureIgnored adds /<dir>/ to .gitignore when missing.
func ensureIgnored(root, dir string) (bool, error) {
	p := filepath.Join(root, ".gitignore")
	b, _ := os.ReadFile(p)
	line := "/" + strings.Trim(dir, "/") + "/"
	for _, l := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(l); t == line || t == strings.Trim(line, "/") || t == strings.TrimPrefix(line, "/") {
			return false, nil
		}
	}
	s := string(b)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	s += "# sub-repos managed by git-workspace\n" + line + "\n"
	return true, os.WriteFile(p, []byte(s), 0o644)
}
