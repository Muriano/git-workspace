package cmd

import (
	"fmt"
	"io"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

var statusOnly []string

type umbrellaInfo struct {
	Root     string `json:"root"`
	Main     string `json:"main_checkout"`
	IsMain   bool   `json:"is_main_checkout"`
	Branch   string `json:"branch,omitempty"`
	Base     string `json:"base"`
	Dirty    int    `json:"dirty"`
	Layout   string `json:"layout"`
	Dir      string `json:"dir"`
	Strategy string `json:"strategy"`
}

func umbrella(cmd *cobra.Command, w *workspace.WS) umbrellaInfo {
	ctx := cmd.Context()
	st, _ := gitx.ReadStatus(ctx, w.Root)
	return umbrellaInfo{Root: w.Root, Main: w.Main, IsMain: w.IsMain, Branch: st.Branch,
		Base: workspace.DefaultBranch(ctx, w.Root), Dirty: st.Dirty, Layout: w.M.Layout, Dir: w.M.Dir,
		Strategy: w.M.Worktrees.Strategy}
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show every sub-repo: present, branch, ahead/behind origin/<base>, dirty, drift",
	Long: `Show the umbrella and each sub-repo of the manifest.

ahead/behind are measured against origin/<base> (never @{u}), detached HEADs are
reported as such, and repos checked out under the workspace dir but missing from
the manifest are listed as orphans.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		w, err := open(cmd.Context())
		if err != nil {
			return err
		}
		rs, err := w.Status(cmd.Context(), splitList(statusOnly))
		if err != nil {
			return err
		}
		u := umbrella(cmd, w)
		orphans := w.Orphans()
		return emit(cmd, map[string]any{"umbrella": u, "repos": rs, "orphans": nonNil(orphans)}, func(o io.Writer) {
			kind := "main checkout"
			if !u.IsMain {
				kind = "worktree"
			}
			fmt.Fprintf(o, "%s  %s  [%s, %s]\n", u.Root, color(cOK, u.Branch), kind, u.Layout)
			for _, r := range rs {
				printStatus(o, r)
			}
			for _, p := range orphans {
				fmt.Fprintf(o, "  %s %-28s %s\n", color(cWarn, "?"), p, "not in manifest (orphan)")
			}
		})
	},
}

func printStatus(o io.Writer, r workspace.RepoStatus) {
	sel := " "
	if r.Selected {
		sel = "*"
	}
	if !r.Present {
		fmt.Fprintf(o, " %s%s %-28s %s\n", sel, color(cDim, "·"), r.Name, color(cDim, "not checked out"))
		return
	}
	br := r.Branch
	if r.Detached {
		br = "(detached " + short(r.Head) + ")"
	}
	info := fmt.Sprintf("%-32s", br)
	if r.Ahead > 0 || r.Behind > 0 {
		info += fmt.Sprintf(" ↑%d ↓%d", r.Ahead, r.Behind)
	}
	mark := color(cOK, "✓")
	if r.Dirty > 0 {
		info += color(cWarn, fmt.Sprintf(" ~%d dirty", r.Dirty))
		mark = color(cWarn, "●")
	}
	if r.Drift {
		info += color(cWarn, " pointer drift (pinned "+short(r.Pinned)+")")
	}
	if r.Error != "" {
		mark, info = color(cErr, "✗"), r.Error
	}
	fmt.Fprintf(o, " %s%s %-28s %s %s\n", sel, mark, r.Name, info, color(cDim, r.Kind))
}

func init() {
	statusCmd.Flags().StringSliceVar(&statusOnly, "only", nil, "limit to these repos")
	rootCmd.AddCommand(statusCmd)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
