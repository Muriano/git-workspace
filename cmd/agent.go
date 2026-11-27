package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Muriano/git-workspace/internal/agent"
	"github.com/Muriano/git-workspace/internal/gitx"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type flagDoc struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Default string `json:"default,omitempty"`
	Usage   string `json:"usage"`
}

type cmdDoc struct {
	Path  string    `json:"path"`
	Use   string    `json:"use"`
	Short string    `json:"short"`
	Flags []flagDoc `json:"flags,omitempty"`
}

func commandDocs(c *cobra.Command, prefix string) []cmdDoc {
	var out []cmdDoc
	for _, s := range c.Commands() {
		if s.Hidden || s.Name() == "help" || s.Name() == "completion" {
			continue
		}
		p := strings.TrimSpace(prefix + " " + s.Name())
		if s.Runnable() {
			d := cmdDoc{Path: p, Use: s.UseLine(), Short: s.Short}
			s.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
				d.Flags = append(d.Flags, flagDoc{f.Name, f.Value.Type(), f.DefValue, f.Usage})
			})
			out = append(out, d)
		}
		out = append(out, commandDocs(s, p)...)
	}
	return out
}

var agentContextCmd = &cobra.Command{
	Use:   "agent-context",
	Short: "Print, as JSON, every command plus the current umbrella state (start here as an agent)",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		var globals []flagDoc
		rootCmd.PersistentFlags().VisitAll(func(f *pflag.Flag) {
			globals = append(globals, flagDoc{f.Name, f.Value.Type(), f.DefValue, f.Usage})
		})
		doc := map[string]any{
			"schema_version": SchemaVersion,
			"version":        Version,
			"invocation":     "git workspace <command> (or git-workspace)",
			"global_flags":   globals,
			"commands":       commandDocs(rootCmd, ""),
			"exit_codes":     map[string]string{"0": "ok", "1": "error", "2": "usage error", "3": "partial: some repo skipped or failed, read the output"},
			"guides":         agent.Topics(),
			"rules": []string{
				"one branch and one pull request per sub-repo; commit inside the sub-repo",
				"never `git add -A` at the umbrella root",
				"never pass --force to drop, repo rm or worktree rm unless the user said to discard that work",
				"give each parallel agent its own `worktree add`",
			},
		}
		if w, err := open(ctx); err == nil {
			rs, _ := w.Status(ctx, nil)
			wts, _ := gitx.Worktrees(ctx, w.Main)
			doc["workspace"] = map[string]any{
				"umbrella": umbrella(cmd, w), "manifest": w.M, "selected": w.St.Selected,
				"repos": rs, "orphans": nonNil(w.Orphans()), "worktrees": wts,
			}
		} else {
			doc["workspace"] = nil
			doc["workspace_error"] = err.Error()
		}
		enc := jsonEncoder(cmd.OutOrStdout())
		return enc.Encode(doc)
	},
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

var guideCmd = &cobra.Command{
	Use:       "guide [topic]",
	Short:     "Show an embedded usage guide, or list the topics",
	ValidArgs: agent.Topics(),
	Args:      cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return emit(cmd, map[string]any{"topics": agent.Topics()}, func(o io.Writer) {
				fmt.Fprintln(o, "topics:", strings.Join(agent.Topics(), ", "))
			})
		}
		g, ok := agent.Guide(args[0])
		if !ok {
			return usageErr(fmt.Errorf("unknown topic %q (topics: %s)", args[0], strings.Join(agent.Topics(), ", ")))
		}
		return emit(cmd, map[string]any{"topic": args[0], "markdown": g}, func(o io.Writer) { fmt.Fprint(o, g) })
	},
}

// skill targets per agent, relative to $HOME (user) or the repo root (project).
var skillDirs = map[string]map[string]string{
	"user": {
		"claude":  ".claude/skills",
		"codex":   ".agents/skills",
		"gemini":  ".gemini/skills",
		"copilot": ".copilot/skills",
	},
	"project": {
		"claude":  ".claude/skills",
		"codex":   ".agents/skills",
		"gemini":  ".gemini/skills",
		"copilot": ".github/skills",
	},
}

var skillOpts struct{ agent, scope string }

func skillTargets(cmd *cobra.Command) ([]string, error) {
	dirs, ok := skillDirs[skillOpts.scope]
	if !ok {
		return nil, usageErr(errors.New("--scope must be user or project"))
	}
	var base string
	if skillOpts.scope == "user" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		base = h
	} else {
		cwd, _ := os.Getwd()
		top, err := gitx.Run(cmd.Context(), cwd, "rev-parse", "--show-toplevel")
		if err != nil {
			return nil, errors.New("--scope project must run inside a git repository")
		}
		base = top
	}
	agents := []string{skillOpts.agent}
	if skillOpts.agent == "all" {
		agents = nil
		for a := range dirs {
			agents = append(agents, a)
		}
		sort.Strings(agents)
	} else if _, ok := dirs[skillOpts.agent]; !ok {
		return nil, usageErr(fmt.Errorf("--agent must be claude, codex, gemini, copilot or all"))
	}
	var out []string
	for _, a := range agents {
		out = append(out, filepath.Join(base, dirs[a], "git-workspace", "SKILL.md"))
	}
	return out, nil
}

type skillResult struct {
	Path   string `json:"path"`
	Action string `json:"action"` // installed | updated | unchanged | skipped (not managed)
}

func writeSkills(cmd *cobra.Command, onlyManaged bool) error {
	targets, err := skillTargets(cmd)
	if err != nil {
		return err
	}
	content := agent.Skill(Version)
	var res []skillResult
	for _, t := range targets {
		old, err := os.ReadFile(t)
		exists := err == nil
		switch {
		case exists && !strings.Contains(string(old), agent.Marker):
			res = append(res, skillResult{t, "skipped (not managed by git-workspace)"})
			continue
		case exists && string(old) == content:
			res = append(res, skillResult{t, "unchanged"})
			continue
		case !exists && onlyManaged:
			continue
		}
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(t, []byte(content), 0o644); err != nil {
			return err
		}
		act := "installed"
		if exists {
			act = "updated"
		}
		res = append(res, skillResult{t, act})
	}
	return emit(cmd, map[string]any{"skills": res}, func(o io.Writer) {
		if len(res) == 0 {
			fmt.Fprintln(o, "no installed git-workspace skills found (use `skills install`)")
		}
		for _, r := range res {
			fmt.Fprintf(o, "  %-10s %s\n", r.Action, r.Path)
		}
	})
}

var skillsCmd = &cobra.Command{Use: "skills", Short: "Install or update the git-workspace skill for coding agents"}

var skillsInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Install SKILL.md where each agent looks for skills (user home or this repo)",
	Example: `  git workspace skills install                      # every agent, user scope
  git workspace skills install --scope project --agent claude`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return writeSkills(cmd, false) },
}

var skillsUpdateCmd = &cobra.Command{
	Use:   "update",
	Short: "Refresh installed git-workspace skills; files without the marker are left alone",
	Args:  cobra.NoArgs,
	RunE:  func(cmd *cobra.Command, args []string) error { return writeSkills(cmd, true) },
}

func init() {
	for _, c := range []*cobra.Command{skillsInstallCmd, skillsUpdateCmd} {
		c.Flags().StringVar(&skillOpts.agent, "agent", "all", "claude|codex|gemini|copilot|all")
		c.Flags().StringVar(&skillOpts.scope, "scope", "user", "user (home directory) or project (repository root)")
	}
	skillsCmd.AddCommand(skillsInstallCmd, skillsUpdateCmd)
	rootCmd.AddCommand(agentContextCmd, guideCmd, skillsCmd)
}
