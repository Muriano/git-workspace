# Working in an umbrella as an agent

1. `git workspace agent-context` → JSON with every command and the current state
   (umbrella, layout, repos, selection, worktrees). Read it first.
2. Pick only the repos the task needs: `git workspace use <repo>...`.
3. `git workspace sync` before starting; respect skipped repos (exit 3).
4. Isolate parallel work: `git workspace worktree add <branch> --repos a,b`, then
   work inside the printed path.
5. Commit inside each sub-repo, one branch and one pull request per repo. Never
   `git add -A` at the umbrella root; the umbrella has its own history.
6. Check `pwd` / `git -C <dir> remote -v` before committing: sub-repos are separate repos.
7. Finish with `git workspace worktree rm <branch>`. If it refuses, report the
   reasons; do not pass `--force` unless the user said to discard that work.

Install this guidance as a skill: `git workspace skills install [--scope user|project]`.
