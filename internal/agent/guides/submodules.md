# Layouts: clones and submodules

`layout: clones` (default): the manifest lists repos; the workspace dir is
git-ignored; nothing pins commits; every repo tracks its branch.

`layout: submodules`: `.gitmodules` is the list (the manifest only adds metadata
such as `default` and `description`); the umbrella pins commits.
- `status` shows `pointer_drift` when a sub-repo HEAD differs from the pinned commit.
- `pin [-m msg]` commits moved pointers. Refuses off the default branch, with other
  umbrella changes, or when a sub-repo HEAD is on no remote. Never pushes.

Import an existing umbrella: `git workspace init --import auto` reads
`.gitmodules`, `workspace.repos` (`<path> <url> <branch>`), `workspace.json`
(`repositories[]`) or `repos.txt` (`<name> [branch]`, needs `--url-prefix`).

`git workspace migrate` turns submodules into plain clones in place: each git dir
moves out of `.git/modules`, so branches, stashes and unpushed commits survive.
Changes are staged, not committed.
