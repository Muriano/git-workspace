package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

var syncOpts struct {
	only       []string
	rebase     bool
	noUmbrella bool
}

var syncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Fetch everything in parallel and fast-forward default branches without losing work",
	Long: `Fetch the umbrella and the selected sub-repos in parallel and bring each
default branch up to date with origin, fast-forward only.

  - base branch not checked out (or held by another worktree): moved safely
  - checked out and clean: merge --ff-only
  - dirty, unpushed, diverged or detached with own commits: skipped, with the reason
  - clean detached HEAD: attached to the base branch
  - --rebase: clean feature branches are rebased onto origin/<base> (aborted on conflict)

Exit code 3 when something was skipped.`,
	Example: `  git workspace sync
  git workspace sync --rebase --only api,web`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		repos, err := w.Resolve(ctx, splitList(syncOpts.only))
		if err != nil {
			return usageErr(err)
		}
		type job struct{ name, dir, base string }
		var jobs []job
		if !syncOpts.noUmbrella && gitx.Ok(ctx, w.Root, "remote", "get-url", "origin") {
			jobs = append(jobs, job{"(umbrella)", w.Root, workspace.DefaultBranch(ctx, w.Root)})
		}
		for _, r := range repos {
			if w.Present(ctx, r) {
				jobs = append(jobs, job{r.Name, w.Dir(r), r.Branch})
			}
		}
		res := gitx.Parallel(w.Jobs, len(jobs), func(i int) workspace.SyncResult {
			j := jobs[i]
			return workspace.SyncRepo(ctx, j.name, j.dir, j.base, syncOpts.rebase, w.Offline)
		})
		bad := 0
		for _, r := range res {
			if r.Action == workspace.ActSkipped || r.Action == workspace.ActError {
				bad++
			}
		}
		err = emit(cmd, map[string]any{"results": res, "skipped_or_failed": bad}, func(o io.Writer) {
			for _, r := range res {
				mark := color(cOK, "✓")
				switch r.Action {
				case workspace.ActSkipped:
					mark = color(cWarn, "⚠")
				case workspace.ActError:
					mark = color(cErr, "✗")
				case workspace.ActUpToDate:
					mark = color(cDim, "=")
				}
				detail := strings.Join(r.Notes, "; ")
				if r.Reason != "" {
					detail = r.Reason
				}
				fmt.Fprintf(o, "  %s %-28s %-11s %s\n", mark, r.Name, r.Action, detail)
			}
		})
		if err == nil && bad > 0 {
			return partial(fmt.Sprintf("%d repo(s) skipped or failed", bad))
		}
		return err
	},
}

func init() {
	f := syncCmd.Flags()
	f.StringSliceVar(&syncOpts.only, "only", nil, "limit to these repos (default: selection, else what is checked out)")
	f.BoolVar(&syncOpts.rebase, "rebase", false, "rebase clean feature branches onto origin/<base>")
	f.BoolVar(&syncOpts.noUmbrella, "no-umbrella", false, "do not sync the umbrella repo itself")
	rootCmd.AddCommand(syncCmd)
}
