# Architecture

```
main.go
cmd/                   cobra commands; JSON/text output (emit), exit codes
internal/manifest/     .gitworkspace.yaml: load, validate, save, importers
internal/workspace/    open umbrella, resolve selection, status, sync, materialize, remove
internal/materialize/  sub-repo checkouts in umbrella worktrees: worktree | clone
internal/safety/       unsaved-work check before any deletion
internal/state/        per-checkout selection in <git-dir>/git-workspace/state.json
internal/gitx/         git without a shell, parallel pool, porcelain parsers
internal/agent/        embedded guides and SKILL.md
internal/testutil/     bare file:// fixtures, no network
```

## Two independent axes

- `layout` (main checkout): `clones` (manifest + ignored dir) or `submodules`
  (`.gitmodules` is the list, the umbrella pins commits).
- `worktrees.strategy` (umbrella worktrees): `worktree` or `clone`.

A sub-repo in an umbrella worktree always comes from the main checkout's clone,
which is cloned first if missing. In the submodules layout the checkout is placed
at the gitlink path; git treats it as a populated submodule. When it is removed the
empty directory is recreated so the gitlink never shows as deleted.

## Invariants

- Nothing is deleted without `safety.Check` (or an explicit `--force`).
- `worktree rm` is all or nothing: every check runs before any removal.
- `sync` never moves a branch checked out in another worktree from outside it.
- The manifest is validated on every load; its paths feed deletions.
- Every git call goes through `gitx.Run`: no shell, `GIT_TERMINAL_PROMPT=0`,
  `GIT_OPTIONAL_LOCKS=0`.
