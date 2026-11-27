package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/manifest"
	"github.com/Muriano/git-workspace/internal/materialize"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

var pinOpts struct {
	message string
	only    []string
}

var pinCmd = &cobra.Command{
	Use:   "pin",
	Short: "Commit moved submodule pointers (submodules layout); never pushes",
	Long: `Stage and commit the gitlinks of sub-repos whose HEAD differs from the pinned
commit. Refuses when:
  - the layout is not submodules
  - the umbrella is not on its default branch, or has other uncommitted changes
  - a sub-repo's HEAD is not on any remote (others could not fetch it)`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		if w.M.Layout != manifest.LayoutSubmodules {
			return fmt.Errorf("pin only applies to the submodules layout (this workspace uses %s)", w.M.Layout)
		}
		base := workspace.DefaultBranch(ctx, w.Root)
		if b := workspace.CurrentBranch(ctx, w.Root); b != base {
			return fmt.Errorf("the umbrella is on %q, not %q: pointers are pinned on the default branch", b, base)
		}
		if out, _ := gitx.Run(ctx, w.Root, "status", "--porcelain", "--ignore-submodules=all"); out != "" {
			return fmt.Errorf("the umbrella has uncommitted changes besides pointers:\n%s", out)
		}
		rs, err := w.Status(ctx, splitList(pinOpts.only))
		if err != nil {
			return err
		}
		var paths, lines, problems []string
		for _, r := range rs {
			if !r.Present || !r.Drift {
				continue
			}
			dir := filepath.Join(w.Root, filepath.FromSlash(r.Path))
			if out, _ := gitx.Run(ctx, dir, "branch", "-r", "--contains", "HEAD"); out == "" {
				problems = append(problems, fmt.Sprintf("%s: HEAD %s is on no remote branch (push it first)", r.Name, r.Head))
				continue
			}
			paths = append(paths, r.Path)
			lines = append(lines, fmt.Sprintf("- %s: %s → %s", r.Name, r.Pinned, r.Head))
		}
		if len(problems) > 0 {
			return errors.New("nothing pinned:\n  " + strings.Join(problems, "\n  "))
		}
		if len(paths) == 0 {
			return emit(cmd, map[string]any{"pinned": []string{}}, func(o io.Writer) { fmt.Fprintln(o, "nothing to pin") })
		}
		msg := pinOpts.message
		if msg == "" {
			msg = "chore(workspace): pin sub-repos"
		}
		msg += "\n\n" + strings.Join(lines, "\n")
		if _, err := gitx.Run(ctx, w.Root, append([]string{"add", "--"}, paths...)...); err != nil {
			return err
		}
		if _, err := gitx.Run(ctx, w.Root, "commit", "--quiet", "-m", msg, "--"); err != nil {
			return err
		}
		sha, _ := gitx.Run(ctx, w.Root, "rev-parse", "--short", "HEAD")
		return emit(cmd, map[string]any{"pinned": paths, "commit": sha}, func(o io.Writer) {
			fmt.Fprintf(o, "%s committed %s (not pushed)\n%s\n", color(cOK, "✓"), sha, strings.Join(lines, "\n"))
		})
	},
}

var migrateDry bool

var migrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Convert a submodules workspace into plain clones without losing work",
	Long: `Turn every submodule into a standalone clone in place: its git dir moves from
.git/modules into the checkout, so branches, stashes and unpushed commits stay.
Then the gitlinks and .gitmodules entries are removed from the index, the
workspace dir is git-ignored and the manifest switches to layout clones.
Nothing is committed: review with git status and commit.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		if w.M.Layout != manifest.LayoutSubmodules {
			return fmt.Errorf("already using layout %s", w.M.Layout)
		}
		if !w.IsMain {
			return fmt.Errorf("run migrate from the umbrella's main checkout (%s)", w.Main)
		}
		if out, _ := gitx.Run(ctx, w.Root, "status", "--porcelain", "--ignore-submodules=all"); out != "" {
			return fmt.Errorf("commit or stash the umbrella's changes first:\n%s", out)
		}
		target := *w.M
		target.Layout = manifest.LayoutClones
		if err := target.Validate(); err != nil {
			return fmt.Errorf("cannot migrate (fix .gitmodules first): %w", err)
		}
		type step struct {
			Name   string `json:"name"`
			Path   string `json:"path"`
			Action string `json:"action"`
		}
		var plan []step
		for _, r := range w.M.Repos {
			dir := w.Dir(r)
			act := "unregister (not checked out)"
			if materialize.Kind(ctx, dir) == "submodule" {
				act = "move git dir into checkout, unregister"
			} else if gitx.IsRepo(ctx, dir) {
				act = "unregister (already standalone)"
			}
			plan = append(plan, step{r.Name, filepath.ToSlash(filepath.Join(w.M.Dir, r.Path)), act})
		}
		if migrateDry {
			return emit(cmd, map[string]any{"dry_run": true, "steps": plan}, func(o io.Writer) {
				for _, s := range plan {
					fmt.Fprintf(o, "  %-28s %-36s %s\n", s.Name, s.Path, s.Action)
				}
			})
		}
		var paths []string
		for _, s := range plan {
			dir := filepath.Join(w.Root, filepath.FromSlash(s.Path))
			if err := workspace.Contained(w.Root, dir); err != nil {
				return err
			}
			if materialize.Kind(ctx, dir) == "submodule" {
				if err := absorbOut(cmd, dir); err != nil {
					return fmt.Errorf("%s: %w (repos listed before it were already made standalone; the index is untouched, re-run after fixing)", s.Name, err)
				}
			}
			paths = append(paths, s.Path)
		}
		if _, err := gitx.Run(ctx, w.Root, append([]string{"rm", "--quiet", "--cached", "--"}, paths...)...); err != nil {
			return err
		}
		for _, p := range paths {
			if name := submoduleName(cmd, w.Root, p); name != "" {
				_, _ = gitx.Run(ctx, w.Root, "config", "-f", ".gitmodules", "--remove-section", "submodule."+name)
				_, _ = gitx.Run(ctx, w.Root, "config", "--remove-section", "submodule."+name)
			}
		}
		if rest, _ := gitx.Run(ctx, w.Root, "config", "-f", ".gitmodules", "--list"); rest == "" {
			_, _ = gitx.Run(ctx, w.Root, "rm", "--quiet", "--cached", "--ignore-unmatch", ".gitmodules")
			_ = os.Remove(filepath.Join(w.Root, ".gitmodules"))
		} else {
			_, _ = gitx.Run(ctx, w.Root, "add", ".gitmodules")
		}
		if _, err := ensureIgnored(w.Root, target.Dir); err != nil {
			return err
		}
		if err := target.Save(w.Root); err != nil {
			return err
		}
		_, _ = gitx.Run(ctx, w.Root, "add", "--", manifest.FileName, ".gitignore")
		return emit(cmd, map[string]any{"migrated": plan}, func(o io.Writer) {
			for _, s := range plan {
				fmt.Fprintf(o, "  %s %-28s %s\n", color(cOK, "✓"), s.Name, color(cDim, s.Action))
			}
			fmt.Fprintln(o, color(cDim, "staged, not committed: review `git status` and commit"))
		})
	},
}

// absorbOut is the reverse of `git submodule absorbgitdirs`.
func absorbOut(cmd *cobra.Command, dir string) error {
	ctx := cmd.Context()
	gd, err := gitx.GitDir(ctx, dir)
	if err != nil {
		return err
	}
	if wts, _ := gitx.Worktrees(ctx, dir); len(wts) > 1 {
		return fmt.Errorf("has %d linked worktree(s); remove them first", len(wts)-1)
	}
	dotgit := filepath.Join(dir, ".git")
	if err := os.Remove(dotgit); err != nil {
		return err
	}
	if err := os.Rename(gd, dotgit); err != nil {
		_ = os.WriteFile(dotgit, []byte("gitdir: "+gd+"\n"), 0o644)
		return err
	}
	// core.worktree is relative to the old location: edit the file, don't let git resolve it
	if _, err := gitx.Run(ctx, os.TempDir(), "config", "--file", filepath.Join(dotgit, "config"), "--unset", "core.worktree"); err != nil && gitx.Ok(ctx, os.TempDir(), "config", "--file", filepath.Join(dotgit, "config"), "core.worktree") {
		return err
	}
	return nil
}

func init() {
	pinCmd.Flags().StringVarP(&pinOpts.message, "message", "m", "", "commit subject")
	pinCmd.Flags().StringSliceVar(&pinOpts.only, "only", nil, "limit to these repos")
	migrateCmd.Flags().BoolVar(&migrateDry, "dry-run", false, "only print what would change")
	rootCmd.AddCommand(pinCmd, migrateCmd)
}
