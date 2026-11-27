# git-workspace

Manage **umbrella repositories**: a repo that hosts other repos side by side
(`workspace/api`, `workspace/web`, …) so people and coding agents share one
context. Not a monorepo: every sub-repo keeps its own history, branches and PRs.

One fast binary replaces the `setup` / `update` / `sync` / `status` Makefiles and
shell scripts that every `*-workspace` repo ends up growing.

```
git workspace init --import auto        # adopt .gitmodules, workspace.repos, workspace.json or repos.txt
git workspace status                    # honest state of every sub-repo
git workspace use api web               # check out only what you need
git workspace sync                      # parallel fetch + safe fast-forward
git workspace branch feat/login         # same branch in umbrella + selected repos
git workspace worktree add feat/login --repos api,web
git workspace worktree rm feat/login    # refuses while anything holds unsaved work
git workspace exec -- make test
```

## Install

```
go install github.com/Muriano/git-workspace@latest
# Homebrew (after the first release): brew install muriano/tap/git-workspace
```

The binary is `git-workspace`, so git runs it as `git workspace`.

## Manifest

`.gitworkspace.yaml` at the umbrella root, versioned:

```yaml
version: 1
dir: workspace                 # folder holding the sub-repos (ignored by git in layout clones)
layout: clones                 # clones | submodules
worktrees:
  strategy: worktree           # worktree | clone
  root: ../worktrees/{repo}    # where umbrella worktrees go
repos:
  - name: api
    path: api                  # relative to dir; nested groups allowed (bots/x)
    url: git@github.com:org/api.git
    branch: main
    default: true              # materialized on init / new worktrees
    description: Public API    # context for agents
```

Which repos are checked out is **per checkout** and never versioned: it lives in
the umbrella's git dir, so every umbrella worktree has its own selection.

## Layouts and strategies

| | |
|---|---|
| `layout: clones` | Plain clones under `dir/`, nothing pinned, each repo tracks its branch. |
| `layout: submodules` | `.gitmodules` is the list; `status` shows pointer drift; `pin` commits pointers. |
| `strategy: worktree` | Sub-repos in umbrella worktrees are `git worktree`s of the main clone. Lightest. |
| `strategy: clone` | Local clones with hard-linked history. Independent branches. |

`git workspace migrate` turns a submodules umbrella into plain clones in place,
keeping branches, stashes and unpushed commits.

## Safety

- `sync` only fast-forwards. It skips repos that are dirty, unpushed, diverged or
  detached with their own commits, and says why. A branch held by another worktree
  is updated inside that worktree (if clean), never moved underneath it.
- `drop`, `repo rm` and `worktree rm` refuse while a checkout has uncommitted
  changes, stashes, commits on no remote, detached commits, ignored secrets
  (`.env`, `*.tfvars`, keys…) or nested submodules with any of those.
  `worktree rm` is all or nothing and leaves `WORKSPACE-CLOSE-BLOCKED.txt`.
- The manifest is validated on every load (no `..`, no absolute paths, known URL
  schemes, safe branch names).

## For agents

```
git workspace agent-context          # JSON: every command + umbrella state
git workspace guide agents           # working rules
git workspace skills install         # SKILL.md for Claude, Codex, Gemini, Copilot (user scope)
git workspace skills install --scope project --agent claude
```

Output is JSON when stdout is not a terminal (`--format json|text` to force),
with `schema_version`. Exit codes: `0` ok, `1` error, `2` usage, `3` partial
(some repo skipped or failed).

## Orca / hooks

When a tool creates the umbrella worktree itself (Orca, an IDE…), let its setup
hook check out the sub-repos inside it:

```yaml
# orca.yaml
scripts:
  setup: git workspace use --all     # or: git workspace use api web
```

To close one, run `git workspace worktree rm <branch>` from the main checkout: it
removes the sub-repos and the umbrella worktree, refusing while work is unsaved.

## Development

```
go test ./...                 # fixtures are local bare repos, no network
goreleaser release --snapshot --clean
```

MIT licensed.
