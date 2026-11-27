package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"

	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/spf13/cobra"
)

var execOnly []string

type execResult struct {
	Name     string `json:"name"`
	Dir      string `json:"dir"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
}

var execCmd = &cobra.Command{
	Use:   "exec [--only a,b] -- <command> [args...]",
	Short: "Run a command in every selected sub-repo, in parallel, output grouped per repo",
	Long: `Run a command (no shell; wrap in sh -c yourself if you need one) in each
selected sub-repo that is checked out. Output is buffered and printed per repo.
Exit code 3 when any command fails.`,
	Example: `  git workspace exec -- git log -1 --oneline
  git workspace exec --only api -- make test
  git workspace exec -- sh -c 'git status -s | wc -l'`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		w, err := open(ctx)
		if err != nil {
			return err
		}
		repos, err := w.Resolve(ctx, splitList(execOnly))
		if err != nil {
			return usageErr(err)
		}
		var dirs, names []string
		for _, r := range repos {
			if w.Present(ctx, r) {
				dirs, names = append(dirs, w.Dir(r)), append(names, r.Name)
			}
		}
		res := gitx.Parallel(w.Jobs, len(dirs), func(i int) execResult {
			return runIn(ctx, names[i], dirs[i], args)
		})
		failed := 0
		for _, r := range res {
			if r.ExitCode != 0 {
				failed++
			}
		}
		err = emit(cmd, map[string]any{"command": args, "results": res}, func(o io.Writer) {
			for _, r := range res {
				mark := color(cOK, "✓")
				if r.ExitCode != 0 {
					mark = color(cErr, fmt.Sprintf("✗ exit %d", r.ExitCode))
				}
				fmt.Fprintf(o, "%s %s\n", mark, color(cOK, "── "+r.Name))
				if r.Output != "" {
					fmt.Fprint(o, r.Output)
					if r.Output[len(r.Output)-1] != '\n' {
						fmt.Fprintln(o)
					}
				}
			}
		})
		if err == nil && failed > 0 {
			return partial(fmt.Sprintf("command failed in %d repo(s)", failed))
		}
		return err
	},
}

func runIn(ctx context.Context, name, dir string, args []string) execResult {
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Dir = dir
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	err := c.Run()
	r := execResult{Name: name, Dir: dir, Output: buf.String()}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		r.ExitCode = ee.ExitCode()
	case err != nil:
		r.ExitCode, r.Output = 127, err.Error()
	}
	return r
}

func init() {
	execCmd.Flags().StringSliceVar(&execOnly, "only", nil, "limit to these repos")
	rootCmd.AddCommand(execCmd)
}
