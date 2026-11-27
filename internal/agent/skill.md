---
name: git-workspace
description: Use in umbrella/workspace repositories that host other repos (a .gitworkspace.yaml at the root, or folders like workspace/ with several git repos): choosing which sub-repos to check out, syncing them, creating the same branch across repos, umbrella worktrees for parallel agents, and closing worktrees without losing work. Replaces Makefile targets like setup/update/sync/status and hand-made git loops over sub-repos.
---
<!-- managed by git-workspace {{VERSION}} -->

# git-workspace

Umbrella repos host several independent repos under one folder (default
`workspace/`). Operate them with `git workspace`, not with hand-written loops of
`cd repo && git ...`.

Start every task with:

    git workspace agent-context     # JSON: commands + umbrella state, repos, selection

Core commands (JSON output when piped; exit 3 = partial, read the reasons):

    git workspace status [--only a,b]
    git workspace use <repo>...                 # check out only what the task needs
    git workspace sync [--rebase]               # safe fast-forward of everything
    git workspace branch <name> [--only a,b]    # same branch in umbrella + repos
    git workspace worktree add <name> --repos a,b [--strategy worktree|clone]
    git workspace worktree rm <name>            # refuses while work is unsaved
    git workspace exec [--only a,b] -- <cmd>

Rules:
- One branch and one pull request per sub-repo; commit inside the sub-repo.
- Never `git add -A` at the umbrella root.
- Never pass `--force` to `drop`, `repo rm` or `worktree rm` unless the user
  explicitly said to discard that work.
- For parallel agents, give each its own `worktree add`; do not share a checkout.

Guides: `git workspace guide quickstart|worktrees|sync|submodules|safety|agents`.
