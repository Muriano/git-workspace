// Package cmd wires the cobra CLI.
package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Muriano/git-workspace/internal/workspace"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Build information, set with -ldflags.
var (
	Version    = "dev"
	CommitHash = "unknown"
	BuildTime  = "unknown"
)

// SchemaVersion versions every JSON document the CLI prints.
const SchemaVersion = 1

// Exit codes.
const (
	ExitOK      = 0
	ExitError   = 1
	ExitUsage   = 2
	ExitPartial = 3
)

var (
	flagFormat  string
	flagJobs    int
	flagChdir   string
	flagOffline bool
)

var rootCmd = &cobra.Command{
	Use:   "git-workspace",
	Short: "Manage umbrella repositories that host other repositories",
	Long: `git-workspace manages umbrella ("workspace") repositories: a repo that hosts
other repos side by side (not a monorepo) to give people and coding agents one
place with all the context.

The umbrella keeps a manifest (.gitworkspace.yaml). Each checkout of the umbrella
(main checkout or worktree) materializes only the sub-repos it needs.

Run as "git workspace <command>". Agents: start with "git workspace agent-context".`,
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if flagChdir != "" {
			if err := os.Chdir(flagChdir); err != nil {
				return usageErr(err)
			}
		}
		switch flagFormat {
		case "auto", "json", "text":
		default:
			return usageErr(fmt.Errorf("--format must be auto, json or text"))
		}
		return nil
	},
}

func init() {
	pf := rootCmd.PersistentFlags()
	pf.StringVar(&flagFormat, "format", "auto", "output format: auto|json|text (auto = text on a terminal, json otherwise)")
	pf.IntVarP(&flagJobs, "jobs", "j", workspace.DefaultJobs(), "parallel git operations")
	pf.StringVarP(&flagChdir, "chdir", "C", "", "run as if started in this directory")
	pf.BoolVar(&flagOffline, "offline", false, "never touch the network (no fetch, no ls-remote)")
	rootCmd.Version = Version
	rootCmd.SetVersionTemplate("{{.Version}}\n")
}

// Execute runs the CLI and exits with the right code.
func Execute() {
	rootCmd.Version = Version
	err := rootCmd.Execute()
	if err == nil {
		return
	}
	var ce *codeErr
	code := ExitError
	if errors.As(err, &ce) {
		code = ce.code
	} else if strings.Contains(err.Error(), "unknown command") || strings.Contains(err.Error(), "flag") || strings.Contains(err.Error(), "arg(s)") {
		code = ExitUsage
	}
	if !(errors.As(err, &ce) && ce.silent) {
		if jsonOut() {
			_ = json.NewEncoder(os.Stderr).Encode(map[string]any{"schema_version": SchemaVersion, "error": err.Error(), "exit_code": code})
		} else {
			fmt.Fprintln(os.Stderr, "error:", err)
		}
	}
	os.Exit(code)
}

type codeErr struct {
	code   int
	err    error
	silent bool // already reported in the command's output
}

func (e *codeErr) Error() string { return e.err.Error() }
func (e *codeErr) Unwrap() error { return e.err }

func usageErr(err error) error { return &codeErr{code: ExitUsage, err: err} }

// partial signals that output was printed and some repos were skipped or failed.
func partial(msg string) error {
	return &codeErr{code: ExitPartial, err: errors.New(msg), silent: true}
}

func jsonOut() bool {
	switch flagFormat {
	case "json":
		return true
	case "text":
		return false
	}
	return !term.IsTerminal(int(os.Stdout.Fd()))
}

// emit prints v as JSON (with schema_version) or calls text.
func emit(cmd *cobra.Command, v map[string]any, text func(w io.Writer)) error {
	out := cmd.OutOrStdout()
	if jsonOut() {
		v["schema_version"] = SchemaVersion
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	text(out)
	return nil
}

func open(ctx context.Context) (*workspace.WS, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	w, err := workspace.Open(ctx, cwd)
	if err != nil {
		return nil, err
	}
	w.Jobs, w.Offline = flagJobs, flagOffline
	return w, nil
}

func splitList(s []string) []string {
	var out []string
	for _, v := range s {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

const (
	cOK   = "\033[32m"
	cWarn = "\033[33m"
	cErr  = "\033[31m"
	cDim  = "\033[2m"
	cOff  = "\033[0m"
)

func color(c, s string) string {
	if os.Getenv("NO_COLOR") != "" || !term.IsTerminal(int(os.Stdout.Fd())) {
		return s
	}
	return c + s + cOff
}
