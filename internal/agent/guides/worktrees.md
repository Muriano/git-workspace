# Umbrella worktrees

`git workspace worktree add <branch> [--repos a,b] [--strategy worktree|clone]`

1. Creates a git worktree of the umbrella at `worktrees.root/<branch>`
   (default `../worktrees/<umbrella>/<branch>`), on `<branch>` from origin/<default>.
2. For each chosen sub-repo, creates a checkout from the main checkout's clone
   (cloning it there first if needed), on a branch with the same name:
   - `worktree` (default): `git worktree` of the sub-repo. Lightest; commits land
     in the shared object store. Git forbids one branch in two worktrees.
   - `clone`: `git clone --local` (hard-linked history), origin pointed at the real
     URL. Fully independent branches; unpushed commits live only there.
3. Records the selection in the worktree's git dir (nothing versioned).

Inside a worktree, `git workspace use <repo>` adds more sub-repos the same way.

`git workspace worktree rm <branch>` checks every sub-repo and the umbrella worktree
for unsaved work first (all or nothing). If anything is found, nothing is removed
and `WORKSPACE-CLOSE-BLOCKED.txt` explains why (it also makes a plain
`git worktree remove` refuse). Branches are kept; clean them with git-gone.

The submodules layout works too: sub-repo checkouts are placed at the gitlink
paths and git sees them as populated submodules.
