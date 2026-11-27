package cmd

import (
	"fmt"
	"io"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/manifest"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

var branchOpts struct {
	only       []string
	noUmbrella bool
	fromHead   bool
}

type branchResult struct {
	Name   string `json:"name"`
	Action string `json:"action"` // created | switched | already | error
	From   string `json:"from,omitempty"`
	Error  string `json:"error,omitempty"`
}

var branchCmd = &cobra.Command{
	Use:   "branch <name>",
	Short: "Create or switch to the same branch in the umbrella and the selected sub-repos",
	Long: `Create (from origin/<base>, or HEAD with --from-head) or switch to <name> in
the umbrella and in every selected sub-repo, so a cross-repo change lives on one
branch name everywhere. Uncommitted changes travel with the switch as in git;
a repo where git refuses is reported and the rest continue.`,
	Example: `  git workspace branch feat/login
  git workspace branch feat/login --only api,web`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		name := args[0]
		if !manifest.ValidBranch(name) {
			return usageErr(fmt.Errorf("invalid branch name %q", name))
		}
		w, err := open(ctx)
		if err != nil {
			return err
		}
		repos, err := w.Resolve(ctx, splitList(branchOpts.only))
		if err != nil {
			return usageErr(err)
		}
		type job struct{ label, dir, base string }
		var jobs []job
		if !branchOpts.noUmbrella {
			jobs = append(jobs, job{"(umbrella)", w.Root, workspace.DefaultBranch(ctx, w.Root)})
		}
		for _, r := range repos {
			if w.Present(ctx, r) {
				jobs = append(jobs, job{r.Name, w.Dir(r), r.Branch})
			}
		}
		res := gitx.Parallel(w.Jobs, len(jobs), func(i int) branchResult {
			j := jobs[i]
			br := branchResult{Name: j.label}
			var err error
			switch {
			case workspace.CurrentBranch(ctx, j.dir) == name:
				br.Action = "already"
			case gitx.HasRef(ctx, j.dir, "refs/heads/"+name):
				br.Action = "switched"
				_, err = gitx.Run(ctx, j.dir, "switch", "--quiet", name)
			default:
				br.Action, br.From = "created", "HEAD"
				if !branchOpts.fromHead && gitx.HasRef(ctx, j.dir, "refs/remotes/origin/"+j.base) {
					br.From = "origin/" + j.base
				}
				_, err = gitx.Run(ctx, j.dir, "switch", "--quiet", "--no-track", "-c", name, br.From)
			}
			if err != nil {
				br.Action, br.Error = "error", err.Error()
			}
			return br
		})
		failed := 0
		for _, r := range res {
			if r.Error != "" {
				failed++
			}
		}
		err = emit(cmd, map[string]any{"branch": name, "results": res}, func(o io.Writer) {
			for _, r := range res {
				mark := color(cOK, "✓")
				if r.Error != "" {
					mark = color(cErr, "✗")
				}
				fmt.Fprintf(o, "  %s %-28s %s %s%s\n", mark, r.Name, r.Action, color(cDim, r.From), r.Error)
			}
		})
		if err == nil && failed > 0 {
			return partial(fmt.Sprintf("%d repo(s) failed", failed))
		}
		return err
	},
}

func init() {
	f := branchCmd.Flags()
	f.StringSliceVar(&branchOpts.only, "only", nil, "limit to these repos")
	f.BoolVar(&branchOpts.noUmbrella, "no-umbrella", false, "leave the umbrella repo alone")
	f.BoolVar(&branchOpts.fromHead, "from-head", false, "create from the current HEAD instead of origin/<base>")
	rootCmd.AddCommand(branchCmd)
}
