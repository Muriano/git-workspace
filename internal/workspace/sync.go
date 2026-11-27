package workspace

import (
	"context"
	"fmt"

	"github.com/Muriano/git-workspace/internal/gitx"
)

// Sync actions.
const (
	ActUpdated  = "updated"
	ActUpToDate = "up-to-date"
	ActSkipped  = "skipped"
	ActError    = "error"
)

// SyncResult reports what sync did to one repository.
type SyncResult struct {
	Name    string   `json:"name"`
	Base    string   `json:"base"`
	Action  string   `json:"action"`
	Notes   []string `json:"notes,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	Rebased bool     `json:"rebased,omitempty"`
}

func (r *SyncResult) skip(format string, a ...any) SyncResult {
	r.Action, r.Reason = ActSkipped, fmt.Sprintf(format, a...)
	return *r
}

func (r *SyncResult) fail(err error) SyncResult {
	r.Action, r.Reason = ActError, err.Error()
	return *r
}

// SyncRepo fetches dir and fast-forwards its base branch without ever losing work:
//   - base not checked out anywhere: move the ref (update-ref, compare-and-swap);
//   - base checked out (here or in another worktree) and clean: merge --ff-only there;
//   - dirty, unpushed commits, diverged, or detached with own commits: skip and say why.
//
// A clean detached HEAD with no own commits is attached to base. With rebase, a clean
// feature branch is rebased onto origin/<base> (aborted on conflict).
func SyncRepo(ctx context.Context, name, dir, base string, rebase, offline bool) SyncResult {
	res := SyncResult{Name: name, Base: base}
	if !offline {
		if _, err := gitx.Run(ctx, dir, "fetch", "--quiet", "--prune", "origin"); err != nil {
			return res.fail(err)
		}
	}
	remote := "refs/remotes/origin/" + base
	if !gitx.HasRef(ctx, dir, remote) {
		return res.skip("origin/%s does not exist", base)
	}
	st, err := gitx.ReadStatus(ctx, dir)
	if err != nil {
		return res.fail(err)
	}
	holder := ""
	if wts, err := gitx.Worktrees(ctx, dir); err == nil {
		for _, wt := range wts {
			if wt.Branch == base && !wt.Prunable {
				holder = wt.Path
			}
		}
	}
	changed := false
	local := "refs/heads/" + base
	switch {
	case !gitx.HasRef(ctx, dir, local):
		if _, err := gitx.Run(ctx, dir, "branch", "--quiet", "--track", base, "origin/"+base); err != nil {
			return res.fail(err)
		}
		res.Notes = append(res.Notes, "created "+base)
		changed = true
	default:
		ahead, behind, err := gitx.AheadBehind(ctx, dir, "origin/"+base, base)
		if err != nil {
			return res.fail(err)
		}
		switch {
		case ahead > 0 && behind > 0:
			return res.skip("%s diverged from origin/%s (%d ahead, %d behind)", base, base, ahead, behind)
		case ahead > 0:
			return res.skip("%s has %d commit(s) not pushed to origin/%s", base, ahead, base)
		case behind == 0:
		case holder == "":
			newSHA, _ := gitx.Run(ctx, dir, "rev-parse", remote)
			oldSHA, _ := gitx.Run(ctx, dir, "rev-parse", local)
			if _, err := gitx.Run(ctx, dir, "update-ref", "-m", "git-workspace sync: fast-forward", local, newSHA, oldSHA); err != nil {
				return res.fail(err)
			}
			res.Notes = append(res.Notes, fmt.Sprintf("%s fast-forwarded %d commit(s)", base, behind))
			changed = true
		default:
			hst, err := gitx.ReadStatus(ctx, holder)
			if err != nil {
				return res.fail(err)
			}
			if hst.Dirty > 0 {
				where := ""
				if !same(holder, dir) {
					where = " (checked out at " + holder + ")"
				}
				return res.skip("%s has %d uncommitted change(s)%s", base, hst.Dirty, where)
			}
			if _, err := gitx.Run(ctx, holder, "merge", "--ff-only", "--quiet", "origin/"+base); err != nil {
				return res.fail(err)
			}
			res.Notes = append(res.Notes, fmt.Sprintf("%s fast-forwarded %d commit(s)", base, behind))
			changed = true
		}
	}

	switch {
	case st.Detached:
		own, _ := gitx.Run(ctx, dir, "rev-list", "--count", "HEAD", "--not", "--remotes", "--branches")
		switch {
		case own != "" && own != "0":
			return res.skip("detached HEAD has %s commit(s) on no branch or remote", own)
		case st.Dirty > 0:
			res.Notes = append(res.Notes, "detached with uncommitted changes: left as is")
		case holder != "":
			res.Notes = append(res.Notes, "detached; "+base+" is checked out at "+holder)
		default:
			if _, err := gitx.Run(ctx, dir, "switch", "--quiet", base); err != nil {
				return res.fail(err)
			}
			res.Notes = append(res.Notes, "attached to "+base)
			changed = true
		}
	case st.Branch != base && rebase:
		if st.Dirty > 0 {
			return res.skip("branch %s has %d uncommitted change(s); not rebased", st.Branch, st.Dirty)
		}
		if gitx.Ok(ctx, dir, "merge-base", "--is-ancestor", "origin/"+base, "HEAD") {
			break
		}
		if _, err := gitx.Run(ctx, dir, "rebase", "--quiet", "origin/"+base); err != nil {
			_, _ = gitx.Run(ctx, dir, "rebase", "--abort")
			return res.skip("rebase of %s onto origin/%s conflicts; aborted, branch untouched", st.Branch, base)
		}
		res.Rebased = true
		res.Notes = append(res.Notes, "rebased "+st.Branch+" onto origin/"+base)
		changed = true
	case st.Branch != base:
		if !gitx.Ok(ctx, dir, "merge-base", "--is-ancestor", "origin/"+base, "HEAD") {
			res.Notes = append(res.Notes, "on "+st.Branch+", behind origin/"+base+" (use --rebase)")
		}
	}
	if changed {
		res.Action = ActUpdated
	} else {
		res.Action = ActUpToDate
	}
	return res
}
