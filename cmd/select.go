package cmd

import (
	"errors"
	"fmt"
	"io"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/manifest"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

type matResult struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Action string `json:"action"`
	Error  string `json:"error,omitempty"`
}

// materializeAll checks out names in parallel and selects the ones that succeed.
func materializeAll(cmd *cobra.Command, w *workspace.WS, names []string, strategy string, noClone bool) ([]matResult, int) {
	ctx := cmd.Context()
	repos := make([]manifest.Repo, 0, len(names))
	var res []matResult
	failed := 0
	for _, n := range names {
		r, err := w.M.Find(n)
		if err != nil {
			res = append(res, matResult{Name: n, Action: "error", Error: err.Error()})
			failed++
			continue
		}
		repos = append(repos, r)
	}
	if noClone {
		for _, r := range repos {
			w.St.Add(r.Name)
			res = append(res, matResult{Name: r.Name, Path: w.Dir(r), Action: "selected"})
		}
		return res, failed
	}
	done := gitx.Parallel(w.Jobs, len(repos), func(i int) matResult {
		r := repos[i]
		act, err := w.Materialize(ctx, r, strategy)
		mr := matResult{Name: r.Name, Path: w.Dir(r), Action: act}
		if err != nil {
			mr.Action, mr.Error = "error", err.Error()
		}
		return mr
	})
	for _, mr := range done {
		if mr.Error != "" {
			failed++
		} else {
			w.St.Add(mr.Name)
		}
	}
	return append(res, done...), failed
}

func printMaterialized(o io.Writer, rs []matResult) {
	for _, r := range rs {
		if r.Error != "" {
			fmt.Fprintf(o, "  %s %-28s %s\n", color(cErr, "✗"), r.Name, r.Error)
			continue
		}
		fmt.Fprintf(o, "  %s %-28s %s\n", color(cOK, "✓"), r.Name, color(cDim, r.Action))
	}
}

var useOpts struct {
	strategy string
	all      bool
}

var useCmd = &cobra.Command{
	Use:   "use <repo>...",
	Short: "Select repos for this checkout and materialize them on demand",
	Long: `Add repos to this checkout's selection and check them out if missing.

In the umbrella's main checkout repos are cloned. In an umbrella worktree they are
created from the main checkout's clone (worktree or local clone strategy) on a
branch named like the umbrella's current branch.`,
	Example: `  git workspace use api web
  git workspace use --all`,
	RunE: func(cmd *cobra.Command, args []string) error {
		w, err := open(cmd.Context())
		if err != nil {
			return err
		}
		names := splitList(args)
		if useOpts.all {
			names = w.M.Names()
		}
		if len(names) == 0 {
			return usageErr(errors.New("name at least one repo (or --all)"))
		}
		res, failed := materializeAll(cmd, w, names, useOpts.strategy, false)
		if err := w.St.Save(cmd.Context(), w.Root); err != nil {
			return err
		}
		err = emit(cmd, map[string]any{"repos": res, "selected": w.St.Selected}, func(o io.Writer) { printMaterialized(o, res) })
		if err == nil && failed > 0 {
			return partial(fmt.Sprintf("%d repo(s) failed", failed))
		}
		return err
	},
}

var dropOpts struct{ force, keep bool }

var dropCmd = &cobra.Command{
	Use:   "drop <repo>...",
	Short: "Unselect repos and remove their checkout here (refuses if there is unsaved work)",
	Example: `  git workspace drop web
  git workspace drop web --keep   # only unselect`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		type dr struct {
			Name    string   `json:"name"`
			Action  string   `json:"action"`
			Reasons []string `json:"reasons,omitempty"`
			Error   string   `json:"error,omitempty"`
		}
		var out []dr
		blocked := 0
		for _, n := range splitList(args) {
			r, err := w.M.Find(n)
			if err != nil {
				return usageErr(err)
			}
			d := dr{Name: n, Action: "unselected"}
			if !dropOpts.keep {
				reasons, err := w.Remove(ctx, r, dropOpts.force)
				d.Reasons = reasons
				switch {
				case errors.Is(err, workspace.ErrBlocked):
					d.Action = "blocked"
					blocked++
				case err != nil:
					d.Action, d.Error = "error", err.Error()
					blocked++
				default:
					d.Action = "removed"
				}
			}
			if d.Action != "blocked" && d.Action != "error" {
				w.St.Remove(n)
			}
			out = append(out, d)
		}
		if err := w.St.Save(ctx, w.Root); err != nil {
			return err
		}
		err = emit(cmd, map[string]any{"repos": out, "selected": w.St.Selected}, func(o io.Writer) {
			for _, d := range out {
				mark := color(cOK, "✓")
				if d.Action == "blocked" || d.Action == "error" {
					mark = color(cErr, "✗")
				}
				fmt.Fprintf(o, "  %s %-28s %s %s\n", mark, d.Name, d.Action, d.Error)
				for _, r := range d.Reasons {
					fmt.Fprintf(o, "      - %s\n", r)
				}
			}
			if blocked > 0 {
				fmt.Fprintln(o, color(cDim, "save or push the work, or pass --force to discard it"))
			}
		})
		if err == nil && blocked > 0 {
			return partial(fmt.Sprintf("%d repo(s) not removed", blocked))
		}
		return err
	},
}

func init() {
	useCmd.Flags().StringVar(&useOpts.strategy, "strategy", "", "worktree|clone (umbrella worktrees only; default from manifest)")
	useCmd.Flags().BoolVar(&useOpts.all, "all", false, "every repo in the manifest")
	dropCmd.Flags().BoolVar(&dropOpts.force, "force", false, "remove even with unsaved work (DISCARDS it)")
	dropCmd.Flags().BoolVar(&dropOpts.keep, "keep", false, "only unselect, keep the checkout")
	rootCmd.AddCommand(useCmd, dropCmd)
}
