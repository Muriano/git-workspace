# git-workspace quickstart

An umbrella ("workspace") repo hosts other repos side by side under one folder
(default `workspace/`) so people and agents share one context. It is not a
monorepo: every sub-repo keeps its own history, branches and pull requests.

    git workspace status                  # umbrella + every sub-repo, honest ahead/behind
    git workspace use api web             # select + check out only what you need
    git workspace sync                    # fetch all in parallel, fast-forward safely
    git workspace branch feat/x           # same branch in umbrella + selected repos
    git workspace worktree add feat/x --repos api,web   # isolated umbrella worktree
    git workspace worktree rm feat/x      # refuses while anything holds unsaved work
    git workspace exec -- git log -1 --oneline

Output is JSON when stdout is not a terminal (`--format json|text` to force).
Every JSON document carries `"schema_version": 1`.
Exit codes: 0 ok · 1 error · 2 usage · 3 partial (some repo skipped/failed; read the output).

More: `git workspace guide worktrees|sync|submodules|safety|agents`.
Machine-readable schema and current state: `git workspace agent-context`.
