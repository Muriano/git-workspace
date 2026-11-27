package cmd

import (
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/manifest"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

var repoCmd = &cobra.Command{
	Use:   "repo",
	Short: "Add, remove or list the sub-repos declared in the manifest",
}

var repoAddOpts struct {
	name, path, branch, description string
	isDefault, noClone              bool
}

func repoNameFromURL(u string) string {
	b := path.Base(strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git"))
	if i := strings.LastIndex(b, ":"); i >= 0 {
		b = b[i+1:]
	}
	return b
}

var repoAddCmd = &cobra.Command{
	Use:   "add <url>",
	Short: "Declare a sub-repo in the manifest and check it out here",
	Example: `  git workspace repo add git@github.com:org/api.git
  git workspace repo add https://github.com/org/bot.git --path bots/bot --branch develop`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		r := manifest.Repo{URL: args[0], Name: repoAddOpts.name, Path: repoAddOpts.path,
			Branch: repoAddOpts.branch, Default: repoAddOpts.isDefault, Description: repoAddOpts.description}
		if r.Name == "" {
			r.Name = repoNameFromURL(r.URL)
		}
		if r.Path == "" {
			r.Path = r.Name
		}
		if r.Branch == "" {
			r.Branch = "main"
		}
		m := *w.M
		m.Repos = append(slices.Clone(w.M.Repos), r)
		if err := m.Validate(); err != nil {
			return usageErr(err)
		}
		if m.Layout == manifest.LayoutSubmodules {
			rel := filepath.ToSlash(filepath.Join(m.Dir, r.Path))
			if _, err := gitx.Run(ctx, w.Root, "submodule", "add", "--quiet", "-b", r.Branch, "--name", rel, "--", r.URL, rel); err != nil {
				return err
			}
		}
		if err := m.Save(w.Root); err != nil {
			return err
		}
		w.M = &m
		res, failed := materializeAll(cmd, w, []string{r.Name}, "", repoAddOpts.noClone)
		if err := w.St.Save(ctx, w.Root); err != nil {
			return err
		}
		err = emit(cmd, map[string]any{"added": r, "repos": res}, func(o io.Writer) {
			fmt.Fprintf(o, "added %s → %s/%s\n", r.Name, m.Dir, r.Path)
			printMaterialized(o, res)
			fmt.Fprintln(o, color(cDim, "commit "+manifest.FileName+" to share it"))
		})
		if err == nil && failed > 0 {
			return partial("checkout failed")
		}
		return err
	},
}

var repoRmForce bool

var repoRmCmd = &cobra.Command{
	Use:   "rm <repo>",
	Short: "Remove a sub-repo from the manifest (and its checkout, if it holds no unsaved work)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		r, err := w.M.Find(args[0])
		if err != nil {
			return usageErr(err)
		}
		reasons, err := w.Remove(ctx, r, repoRmForce)
		if errors.Is(err, workspace.ErrBlocked) {
			return fmt.Errorf("%s has unsaved work, nothing changed:\n  - %s\n(save it or pass --force)", r.Name, strings.Join(reasons, "\n  - "))
		}
		if err != nil {
			return err
		}
		m := *w.M
		m.Repos = slices.DeleteFunc(slices.Clone(m.Repos), func(x manifest.Repo) bool { return x.Name == r.Name })
		if m.Layout == manifest.LayoutSubmodules {
			rel := filepath.ToSlash(filepath.Join(m.Dir, r.Path))
			if _, err := gitx.Run(ctx, w.Root, "rm", "--quiet", "-r", "--cached", "--", rel); err != nil {
				return err
			}
			if name := submoduleName(cmd, w.Root, rel); name != "" {
				if _, err := gitx.Run(ctx, w.Root, "config", "-f", ".gitmodules", "--remove-section", "submodule."+name); err != nil {
					return err
				}
			}
			_, _ = gitx.Run(ctx, w.Root, "add", ".gitmodules")
		}
		if err := m.Save(w.Root); err != nil {
			return err
		}
		w.St.Remove(r.Name)
		if err := w.St.Save(ctx, w.Root); err != nil {
			return err
		}
		return emit(cmd, map[string]any{"removed": r.Name}, func(o io.Writer) {
			fmt.Fprintf(o, "removed %s from the manifest\n", r.Name)
		})
	},
}

var repoLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List the repos in the manifest with their selection and checkout state",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		type row struct {
			manifest.Repo
			Present  bool `json:"present"`
			Selected bool `json:"selected"`
		}
		var rows []row
		for _, r := range w.M.Repos {
			rows = append(rows, row{r, w.Present(ctx, r), slices.Contains(w.St.Selected, r.Name)})
		}
		return emit(cmd, map[string]any{"repos": rows}, func(o io.Writer) {
			for _, r := range rows {
				sel := " "
				if r.Selected {
					sel = "*"
				}
				fmt.Fprintf(o, "%s %-28s %-36s %-10s %s\n", sel, r.Name, w.M.Dir+"/"+r.Path, r.Branch, color(cDim, r.Description))
			}
		})
	},
}

func init() {
	f := repoAddCmd.Flags()
	f.StringVar(&repoAddOpts.name, "name", "", "repo name (default: from the URL)")
	f.StringVar(&repoAddOpts.path, "path", "", "path under the workspace dir (default: name)")
	f.StringVar(&repoAddOpts.branch, "branch", "", "default branch (default: main)")
	f.StringVar(&repoAddOpts.description, "description", "", "one line for humans and agents")
	f.BoolVar(&repoAddOpts.isDefault, "default", false, "materialize on init / new worktrees by default")
	f.BoolVar(&repoAddOpts.noClone, "no-clone", false, "only declare it")
	repoRmCmd.Flags().BoolVar(&repoRmForce, "force", false, "remove the checkout even with unsaved work (DISCARDS it)")
	repoCmd.AddCommand(repoAddCmd, repoRmCmd, repoLsCmd)
	rootCmd.AddCommand(repoCmd)
}

// submoduleName finds the .gitmodules section name whose path is rel.
func submoduleName(cmd *cobra.Command, root, rel string) string {
	out, _ := gitx.Run(cmd.Context(), root, "config", "-f", ".gitmodules", "--get-regexp", `^submodule\..*\.path$`)
	for _, l := range gitx.Lines(out) {
		k, v, _ := strings.Cut(l, " ")
		if v == rel {
			return strings.TrimSuffix(strings.TrimPrefix(k, "submodule."), ".path")
		}
	}
	return ""
}
