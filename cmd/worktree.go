package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/Muriano/git-workspace/internal/manifest"
	"github.com/Muriano/git-workspace/internal/safety"
	"github.com/Muriano/git-workspace/internal/state"
	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
)

// BlockedMarker is left in an umbrella worktree whose removal was refused. It is an
// untracked file, so a plain `git worktree remove` refuses too.
const BlockedMarker = "WORKSPACE-CLOSE-BLOCKED.txt"

var worktreeCmd = &cobra.Command{
	Use:     "worktree",
	Aliases: []string{"wt"},
	Short:   "Umbrella worktrees with their own sub-repo checkouts",
	Long: `An umbrella worktree is a git worktree of the umbrella plus, for each selected
sub-repo, a checkout created from the main checkout's clone:

  strategy worktree  git worktree of the sub-repo (lightest; commits are shared)
  strategy clone     local clone with hard-linked history (independent branches)

Every sub-repo gets a branch named like the umbrella worktree.`,
}

var wtAddOpts struct {
	repos    []string
	strategy string
	path     string
}

func worktreePath(w *workspace.WS, name string) string {
	root := strings.ReplaceAll(w.M.Worktrees.Root, "{repo}", filepath.Base(w.Main))
	if !filepath.IsAbs(root) {
		root = filepath.Join(w.Main, root)
	}
	return filepath.Join(root, strings.ReplaceAll(name, "/", "-"))
}

var wtAddCmd = &cobra.Command{
	Use:   "add <branch>",
	Short: "Create an umbrella worktree on <branch> and materialize the chosen sub-repos in it",
	Example: `  git workspace worktree add feat/login --repos api,web
  git workspace worktree add spike --strategy clone`,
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
		strategy := wtAddOpts.strategy
		if strategy == "" {
			strategy = w.M.Worktrees.Strategy
		}
		if strategy != manifest.StrategyWorktree && strategy != manifest.StrategyClone {
			return usageErr(fmt.Errorf("--strategy must be worktree or clone"))
		}
		p := wtAddOpts.path
		if p == "" {
			p = worktreePath(w, name)
			// the root comes from the versioned manifest: never follow a symlink to get there
			if err := workspace.Contained(filepath.Dir(w.Main), p); err != nil {
				return fmt.Errorf("worktrees.root: %w", err)
			}
		}
		if p, err = filepath.Abs(p); err != nil {
			return err
		}
		if ents, err := os.ReadDir(p); err == nil && len(ents) > 0 {
			return fmt.Errorf("%s already exists and is not empty", p)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		base := workspace.DefaultBranch(ctx, w.Main)
		gargs := []string{"worktree", "add", "--quiet"}
		from := ""
		if gitx.HasRef(ctx, w.Main, "refs/heads/"+name) {
			gargs = append(gargs, p, name)
		} else {
			from = base
			if gitx.HasRef(ctx, w.Main, "refs/remotes/origin/"+base) {
				from = "origin/" + base
			}
			gargs = append(gargs, "--no-track", "-b", name, p, from)
		}
		if _, err := gitx.Run(ctx, w.Main, gargs...); err != nil {
			return err
		}
		notes := []string{}
		if _, err := os.Stat(filepath.Join(p, manifest.FileName)); err != nil {
			if err := w.M.Save(p); err != nil {
				return err
			}
			notes = append(notes, manifest.FileName+" is not committed on "+name+": copied as an untracked file")
		}
		wt, err := workspace.OpenAt(ctx, p, w.M)
		if err != nil {
			return err
		}
		wt.Jobs, wt.Offline = flagJobs, flagOffline
		names := splitList(wtAddOpts.repos)
		if len(names) == 0 {
			names = w.St.Selected
		}
		if len(names) == 0 {
			for _, r := range w.M.Repos {
				if r.Default {
					names = append(names, r.Name)
				}
			}
		}
		res, failed := materializeAll(cmd, wt, names, strategy, false)
		wt.St.Strategy = strategy
		if err := wt.St.Save(ctx, p); err != nil {
			return err
		}
		err = emit(cmd, map[string]any{"path": p, "branch": name, "from": from, "strategy": strategy, "repos": res, "notes": notes},
			func(o io.Writer) {
				fmt.Fprintf(o, "worktree %s on %s (%s)\n", p, color(cOK, name), strategy)
				printMaterialized(o, res)
				for _, n := range notes {
					fmt.Fprintln(o, color(cWarn, "note: "+n))
				}
				fmt.Fprintln(o, color(cDim, "cd "+p))
			})
		if err == nil && failed > 0 {
			return partial(fmt.Sprintf("%d repo(s) failed", failed))
		}
		return err
	},
}

type wtInfo struct {
	Path     string   `json:"path"`
	Branch   string   `json:"branch,omitempty"`
	Main     bool     `json:"main"`
	Strategy string   `json:"strategy,omitempty"`
	Selected []string `json:"selected"`
	Present  []string `json:"present"`
	Blocked  bool     `json:"blocked"`
}

var wtLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List umbrella worktrees with their selected and checked-out sub-repos",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		wts, err := gitx.Worktrees(ctx, w.Main)
		if err != nil {
			return err
		}
		infos := gitx.Parallel(w.Jobs, len(wts), func(i int) wtInfo {
			t := wts[i]
			in := wtInfo{Path: t.Path, Branch: t.Branch, Main: i == 0, Selected: []string{}, Present: []string{}}
			if st, err := state.Load(ctx, t.Path); err == nil {
				in.Strategy = st.Strategy
				in.Selected = append(in.Selected, st.Selected...)
			}
			for _, r := range w.M.Repos {
				if gitx.IsRepo(ctx, w.M.RepoDir(t.Path, r)) {
					in.Present = append(in.Present, r.Name)
				}
			}
			_, err := os.Stat(filepath.Join(t.Path, BlockedMarker))
			in.Blocked = err == nil
			return in
		})
		return emit(cmd, map[string]any{"worktrees": infos}, func(o io.Writer) {
			for _, in := range infos {
				tag := ""
				if in.Main {
					tag = color(cDim, " (main)")
				}
				if in.Blocked {
					tag += color(cErr, " BLOCKED")
				}
				fmt.Fprintf(o, "%-60s %s%s  %s\n", in.Path, color(cOK, in.Branch), tag, color(cDim, strings.Join(in.Present, ",")))
			}
		})
	},
}

var wtRmForce bool

var wtRmCmd = &cobra.Command{
	Use:   "rm <branch|path>",
	Short: "Remove an umbrella worktree and its sub-repo checkouts, refusing if any holds unsaved work",
	Long: `Check every sub-repo checkout of the worktree for unsaved work (uncommitted
changes, stashes, commits on no remote, detached commits, ignored local secrets
such as .env or *.tfvars, nested submodules). If anything is found nothing is
removed and ` + BlockedMarker + ` lists why. Otherwise the sub-repos and then the
umbrella worktree are removed. Branches are kept (clean them with git-gone).`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		wts, err := gitx.Worktrees(ctx, w.Main)
		if err != nil {
			return err
		}
		target := ""
		abs, _ := filepath.Abs(args[0])
		for i, t := range wts {
			if i == 0 {
				continue
			}
			if t.Branch == args[0] || t.Path == abs || filepath.Base(t.Path) == strings.ReplaceAll(args[0], "/", "-") {
				target = t.Path
				break
			}
		}
		if target == "" {
			return usageErr(fmt.Errorf("no umbrella worktree matches %q (see `git workspace worktree ls`)", args[0]))
		}
		var dirs []string
		for _, r := range w.M.Repos {
			if d := w.M.RepoDir(target, r); dirExists(d) {
				dirs = append(dirs, d)
			}
		}
		wtWS := &workspace.WS{Root: target, M: w.M}
		for _, o := range wtWS.Orphans() {
			dirs = append(dirs, filepath.Join(target, filepath.FromSlash(o)))
		}
		type rr struct {
			Dir     string   `json:"dir"`
			Removed bool     `json:"removed"`
			Reasons []string `json:"reasons,omitempty"`
			Error   string   `json:"error,omitempty"`
		}
		// check everything first: all or nothing
		checks := gitx.Parallel(w.Jobs, len(dirs), func(i int) rr {
			return rr{Dir: dirs[i], Reasons: workspace.Unsaved(ctx, dirs[i], w.Offline)}
		})
		// the umbrella worktree itself: its commits are shared, its work tree is not
		if out, _ := gitx.Run(ctx, target, "status", "--porcelain", "--ignore-submodules=all"); out != "" {
			var n int
			for _, l := range gitx.Lines(out) {
				if l != "?? "+manifest.FileName && l != "?? "+BlockedMarker {
					n++
				}
			}
			if n > 0 {
				checks = append(checks, rr{Dir: target, Reasons: []string{fmt.Sprintf("umbrella worktree has %d uncommitted change(s)", n)}})
			}
		}
		if hits := safety.IgnoredSecrets(ctx, target, w.M.Dir); len(hits) > 0 {
			checks = append(checks, rr{Dir: target, Reasons: []string{"umbrella worktree has ignored local secrets: " + strings.Join(hits, ", ")}})
		}
		blocked := 0
		for _, c := range checks {
			if len(c.Reasons) > 0 {
				blocked++
			}
		}
		marker := filepath.Join(target, BlockedMarker)
		if blocked > 0 && !wtRmForce {
			var b strings.Builder
			b.WriteString("git-workspace refused to remove this worktree. Unsaved work:\n\n")
			for _, c := range checks {
				for _, r := range c.Reasons {
					rel, _ := filepath.Rel(target, c.Dir)
					fmt.Fprintf(&b, "%s: %s\n", rel, r)
				}
			}
			b.WriteString("\nSave or push it and run `git workspace worktree rm` again (or --force to discard it).\n")
			if err := os.WriteFile(marker, []byte(b.String()), 0o644); err != nil {
				return err
			}
			err := emit(cmd, map[string]any{"path": target, "removed": false, "blocked": checks, "marker": marker}, func(o io.Writer) {
				fmt.Fprintf(o, "%s %s\n", color(cErr, "✗ not removed:"), target)
				fmt.Fprint(o, b.String())
			})
			if err == nil {
				return partial("unsaved work")
			}
			return err
		}
		_ = os.Remove(marker)
		checks = checks[:len(dirs)]
		res := make([]rr, len(dirs))
		failed := 0
		for i, d := range dirs {
			res[i] = rr{Dir: d, Reasons: checks[i].Reasons}
			if _, err := workspace.RemoveDir(ctx, target, d, false, wtRmForce, w.Offline); err != nil {
				res[i].Error = err.Error()
				failed++
			} else {
				res[i].Removed = true
			}
		}
		if failed > 0 {
			_ = emit(cmd, map[string]any{"path": target, "removed": false, "repos": res}, func(o io.Writer) {
				for _, r := range res {
					if r.Error != "" {
						fmt.Fprintf(o, "%s %s: %s\n", color(cErr, "✗"), r.Dir, r.Error)
					}
				}
			})
			return partial("could not remove every sub-repo")
		}
		if out, _ := gitx.Run(ctx, target, "status", "--porcelain", "--", manifest.FileName); strings.HasPrefix(out, "??") {
			_ = os.Remove(filepath.Join(target, manifest.FileName))
		}
		gargs := []string{"worktree", "remove"}
		if wtRmForce {
			gargs = append(gargs, "--force")
		}
		if _, err := gitx.Run(ctx, w.Main, append(gargs, target)...); err != nil {
			return fmt.Errorf("sub-repos removed, but the umbrella worktree was not: %w", err)
		}
		_, _ = gitx.Run(ctx, w.Main, "worktree", "prune")
		return emit(cmd, map[string]any{"path": target, "removed": true, "repos": res}, func(o io.Writer) {
			fmt.Fprintf(o, "%s removed %s (%d sub-repo checkout(s))\n", color(cOK, "✓"), target, len(res))
		})
	},
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func init() {
	f := wtAddCmd.Flags()
	f.StringSliceVar(&wtAddOpts.repos, "repos", nil, "sub-repos to materialize (default: this checkout's selection, else defaults)")
	f.StringVar(&wtAddOpts.strategy, "strategy", "", "worktree|clone (default from manifest)")
	f.StringVar(&wtAddOpts.path, "path", "", "where to create it (default: worktrees.root/<branch>)")
	wtRmCmd.Flags().BoolVar(&wtRmForce, "force", false, "remove even with unsaved work (DISCARDS it)")
	worktreeCmd.AddCommand(wtAddCmd, wtLsCmd, wtRmCmd)
	rootCmd.AddCommand(worktreeCmd)
}
