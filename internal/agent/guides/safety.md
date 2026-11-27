# Safety rules

git-workspace never runs `reset --hard`, never force-pushes, never commits your
changes for you, and never deletes a checkout that holds unsaved work:

- uncommitted changes (tracked or untracked)
- stashes (local clones only; worktrees share them with the main clone)
- commits on no remote (a branch whose tip equals a `refs/pull/*/head` counts as
  saved: squash-merged and deleted)
- detached HEAD with commits on no branch or remote
- ignored local secrets: `.env*` (not `.env.example`), `*.tfvars`, `*.tfstate`,
  `*.pem`, `*.key`, `*.p12`, `id_rsa*`, `id_ed25519*`, `credentials.json`, `*.kubeconfig`
- any of the above inside nested submodules

`--force` exists on removals and discards that work: only when told to.

The manifest is validated on every load because its paths feed deletions:
relative paths only, no `..`, `.git` or leading `-`, no overlaps, URLs limited to
`git@host:`, `https://`, `ssh://` and `file:///`, safe branch names.

Running from inside a sub-repo operates on the umbrella above it.
