# sync: bring everything up to date without losing work

`git workspace sync [--only a,b] [--rebase] [--no-umbrella]`

Fetches the umbrella and the selected sub-repos in parallel. For each repo's
default branch (manifest `branch`, e.g. main), fast-forward only:

| situation | what happens |
|---|---|
| base branch not checked out anywhere | ref moved (compare-and-swap update-ref) |
| base checked out here or in another worktree, clean | `merge --ff-only` inside that worktree, so its files follow |
| base checked out somewhere with uncommitted changes | skipped, says where |
| base has unpushed commits or diverged | skipped |
| detached HEAD with commits on no branch/remote | skipped |
| clean detached HEAD | attached to the base branch |
| feature branch + `--rebase`, clean | rebased onto origin/<base>; conflict → aborted, untouched |

A branch held by another worktree is never moved underneath it: that would leave
phantom changes there that revert the new commits if committed.

ahead/behind always compare against `origin/<base>`, never `@{u}`.
Exit code 3 means at least one repo was skipped: read `results[].reason`.
