// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	branchLocationLocal  = "local"
	branchLocationRemote = "remote"
)

// collectCleanupCandidates gathers local merged/stale/gone refs and, when
// DeleteRemote && IncludeMerged, remote-only merged refs. DeleteRemote &&
// IncludeSuperseded adds unmerged bot remotes whose version target already
// landed. Stale never considers remote-only names: an unmerged remote bot
// branch may be an open PR.
//
//nolint:gocognit,gocyclo // three cleanup types plus remote-merged pairing
func (c *client) collectCleanupCandidates(
	ctx context.Context,
	repoPath, baseBranch, remote, currentBranch string,
	opts BulkCleanupOptions,
	result *RepositoryCleanupResult,
) []branchInfo {
	var toDelete []branchInfo

	if opts.IncludeGone {
		// Ahead of every listing: a fetch between them would let the preview
		// and the run that follows it classify the same branch differently.
		// Non-interactive to prevent credential prompts.
		_, _ = c.executor.RunWithEnv(ctx, repoPath, nonInteractiveEnv, "fetch", "--prune") //nolint:errcheck // best-effort prune; the listings read whatever is cached
	}

	// Non-canonical has rules of its own and does not depend on the base.
	if opts.BaseBranch != "" && (opts.IncludeMerged || opts.IncludeStale || opts.IncludeGone || opts.IncludeSuperseded) {
		if err := RequireBase(ctx, c.executor, repoPath, baseBranch); err != nil {
			result.Error = errors.Join(result.Error, err)
			opts.IncludeMerged, opts.IncludeStale, opts.IncludeGone, opts.IncludeSuperseded = false, false, false, false
		}
	}

	isBase := BaseBranchMatcher(ctx, c.executor, repoPath, baseBranch)
	// Every listing except non-canonical asks this.
	isKept := func(name string) bool {
		return isBase(name) || c.isProtectedBranch(name, currentBranch, opts.ProtectPatterns)
	}

	inUseReason := InUseReason
	isInUse, err := InUseMatcher(ctx, c.executor, repoPath)
	if err != nil {
		result.Error = errors.Join(result.Error, err)
		isInUse = func(string) bool { return true } // no local branch is safe to delete
		inUseReason = inUseUnknownReason
	}
	isKeptLocal := func(name string) bool { return isKept(name) || isInUse(name) }

	if opts.IncludeMerged {
		merged, err := c.getMergedBranches(ctx, repoPath, baseBranch)
		if err != nil {
			result.addListError("merged branches", err)
		} else {
			for _, b := range merged {
				if isKeptLocal(b) {
					result.ProtectedCount++
					continue
				}
				if opts.BotsOnly && !IsBotBranch(b) {
					continue
				}
				toDelete = append(toDelete, branchInfo{name: b, reason: "merged", location: branchLocationLocal})
				result.MergedCount++
			}
		}
	}

	if opts.IncludeStale {
		stale, err := c.getStaleBranches(ctx, repoPath, opts.StaleThreshold)
		if err != nil {
			result.addListError("stale branches", err)
		} else {
			for _, b := range stale {
				if isKeptLocal(b) {
					if !containsBranch(toDelete, b, branchLocationLocal) {
						result.ProtectedCount++
					}
					continue
				}
				if opts.BotsOnly && !IsBotBranch(b) {
					continue
				}
				if containsBranch(toDelete, b, branchLocationLocal) {
					continue
				}
				toDelete = append(toDelete, branchInfo{name: b, reason: "stale", location: branchLocationLocal})
				result.StaleCount++
			}
		}
	}

	if opts.IncludeGone {
		gone, err := c.getGoneBranches(ctx, repoPath)
		if err != nil {
			result.addListError("gone branches", err)
		} else {
			for _, b := range gone {
				if isKeptLocal(b) {
					if !containsBranch(toDelete, b, branchLocationLocal) {
						result.ProtectedCount++
					}
					continue
				}
				if opts.BotsOnly && !IsBotBranch(b) {
					continue
				}
				if containsBranch(toDelete, b, branchLocationLocal) {
					continue
				}
				toDelete = append(toDelete, branchInfo{name: b, reason: "gone", location: branchLocationLocal})
				result.GoneCount++
			}
		}
	}

	if opts.IncludeNonCanonical {
		toDelete = c.appendNonCanonical(ctx, repoPath, remote, currentBranch, isInUse, inUseReason, opts, result, toDelete)
	}

	if opts.DeleteRemote && opts.IncludeMerged {
		toDelete = c.appendRemoteMerged(ctx, repoPath, remote, baseBranch, isKept, opts, result, toDelete)
	}

	if opts.DeleteRemote && opts.IncludeSuperseded {
		toDelete = c.appendRemoteSuperseded(ctx, repoPath, remote, baseBranch, isKept, result, toDelete)
	}

	if base := c.protectedBase(ctx, repoPath, remote, baseBranch, opts); base != "" {
		for i := range toDelete {
			if toDelete[i].reason == "merged" && toDelete[i].location == branchLocationLocal {
				toDelete[i].mergedInto = base
			}
		}
	}

	return toDelete
}

// protectedBase returns the full ref name of base when it is a built-in protected
// branch, local or on remote, and "" otherwise. No cleanup selects those for
// deletion, in this repository or in a worktree that shares its refs, so what they
// contain stays reachable. IncludeNonCanonical is the exception: it retires
// duplicate trunks.
func (c *client) protectedBase(ctx context.Context, repoPath, remote, base string, opts BulkCleanupOptions) string {
	if opts.IncludeNonCanonical {
		return ""
	}
	out, err := c.executor.RunOutput(ctx, repoPath, "rev-parse", "--symbolic-full-name", base)
	if err != nil {
		return ""
	}
	ref := strings.TrimSpace(out)
	for _, prefix := range []string{"refs/heads/", "refs/remotes/" + remoteRef(remote, "")} {
		if name, ok := strings.CutPrefix(ref, prefix); ok && IsProtected(name) && c.isListedRef(ctx, repoPath, prefix, ref) {
			return ref
		}
	}
	return ""
}

// isListedRef reports whether ref exists under prefix spelled exactly so, and no
// other ref there differs from it only in case. On a filesystem that ignores case
// git resolves develop to a branch named Develop, and with both present it may read
// either one, so the answer about what base contains could be about the other branch.
func (c *client) isListedRef(ctx context.Context, repoPath, prefix, ref string) bool {
	out, err := c.executor.RunOutput(ctx, repoPath, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return false
	}
	found := false
	for name := range strings.Lines(out) {
		name = strings.TrimSpace(name)
		if name == ref {
			found = true
		} else if strings.EqualFold(name, ref) {
			return false
		}
	}
	return found
}

// addListError records a branch listing that failed. Collection goes on with the
// other listings; processCleanupRepository turns the record into the status.
func (r *RepositoryCleanupResult) addListError(what string, err error) {
	r.Error = errors.Join(r.Error, fmt.Errorf("failed to list %s: %w", what, err))
}

// firstExistingRef returns the first candidate git can resolve, or "".
func (c *client) firstExistingRef(ctx context.Context, repoPath string, candidates ...string) string {
	for _, candidate := range candidates {
		if c.refExists(ctx, repoPath, candidate) {
			return candidate
		}
	}
	return ""
}

// remoteRef builds the remote-tracking ref name used for ancestry probes.
func remoteRef(remote, name string) string {
	if remote == "" {
		remote = DefaultRemoteName
	}
	return remote + "/" + name
}

// appendRemoteMerged adds remote-tracking names whose tips are ancestors of
// base. Local merged names that already have a same-named remote-tracking
// ref are scheduled for remote delete too — that is the advertised --remote
// behavior that previously did nothing.
func (c *client) appendRemoteMerged(
	ctx context.Context,
	repoPath, remote, baseBranch string,
	isKept func(name string) bool,
	opts BulkCleanupOptions,
	result *RepositoryCleanupResult,
	toDelete []branchInfo,
) []branchInfo {
	remoteNames, err := c.listRemoteTrackingNames(ctx, repoPath, remote)
	if err != nil {
		result.addListError("remote branches", err)
		return toDelete
	}
	remoteSet := make(map[string]bool, len(remoteNames))
	for _, name := range remoteNames {
		remoteSet[name] = true
	}

	for _, b := range toDelete {
		if b.location != branchLocationLocal || b.reason != "merged" {
			continue
		}
		if !remoteSet[b.name] {
			continue
		}
		if isKept(b.name) {
			continue
		}
		if containsBranch(toDelete, b.name, branchLocationRemote) {
			continue
		}
		if !c.isRefAncestor(ctx, repoPath, remote+"/"+b.name, baseBranch) {
			continue
		}
		info, ok := c.remoteDeleteCandidate(ctx, repoPath, remote, b.name, "merged")
		if !ok {
			continue
		}
		toDelete = append(toDelete, info)
		result.MergedCount++
	}

	for _, name := range remoteNames {
		if isKept(name) {
			continue
		}
		if opts.BotsOnly && !IsBotBranch(name) {
			continue
		}
		if containsBranch(toDelete, name, branchLocationRemote) {
			continue
		}
		if !c.isRefAncestor(ctx, repoPath, remote+"/"+name, baseBranch) {
			continue
		}
		info, ok := c.remoteDeleteCandidate(ctx, repoPath, remote, name, "merged")
		if !ok {
			continue
		}
		toDelete = append(toDelete, info)
		result.MergedCount++
	}

	return toDelete
}

// appendRemoteSuperseded adds remote-tracking bot names whose tips are not
// ancestors of base but whose version target is already on base. Human
// topic branches are never included: BotRemoteBranches only returns bot names.
func (c *client) appendRemoteSuperseded(
	ctx context.Context,
	repoPath, remote, baseBranch string,
	isKept func(name string) bool,
	result *RepositoryCleanupResult,
	toDelete []branchInfo,
) []branchInfo {
	repo := &Repository{Path: repoPath}
	_, superseded, _, err := c.BotRemoteBranches(ctx, repo, baseBranch)
	if err != nil {
		result.addListError("superseded branches", err)
		return toDelete
	}
	for _, name := range superseded {
		if isKept(name) {
			continue
		}
		if containsBranch(toDelete, name, branchLocationRemote) {
			continue
		}
		info, ok := c.remoteDeleteCandidate(ctx, repoPath, remote, name, "superseded")
		if !ok {
			continue
		}
		toDelete = append(toDelete, info)
		result.SupersededCount++
	}
	return toDelete
}

// nonCanonicalReason tags candidates retired for duplicating the declared
// canonical branch. It reaches the JSON output as the entry's Reason.
const nonCanonicalReason = "non-canonical"

// executeCleanupDeletes attempts every candidate and returns both outcomes.
//
// It returns the failures rather than only logging them because the caller
// reports a count to the operator: a delete that git refused must not be
// counted as one that happened.
func (c *client) executeCleanupDeletes(
	ctx context.Context,
	repoPath, remote string,
	toDelete []branchInfo,
	logger Logger,
	relPath string,
	remoteDeleteGuards ...func(ctx context.Context, repoPath string) error,
) (deleted []branchInfo, failed []CleanupFailureEntry) {
	var remoteDeleteGuard func(ctx context.Context, repoPath string) error
	if len(remoteDeleteGuards) > 0 {
		remoteDeleteGuard = remoteDeleteGuards[0]
	}
	for _, b := range toDelete {
		if b.location == branchLocationRemote && remoteDeleteGuard != nil {
			if err := remoteDeleteGuard(ctx, repoPath); err != nil {
				failed = append(failed, CleanupFailureEntry{
					Name: b.name, Reason: b.reason, Location: b.location, Error: err.Error(),
				})
				continue
			}
		}
		err := c.deleteCleanupBranch(ctx, repoPath, remote, b)
		if err == nil {
			deleted = append(deleted, b)
			continue
		}
		logger.Warn("failed to delete branch", "repo", relPath, "branch", b.name, "location", b.location, "error", err)
		failed = append(failed, CleanupFailureEntry{
			Name:     b.name,
			Reason:   b.reason,
			Location: b.location,
			Error:    err.Error(),
		})
	}

	return deleted, failed
}

func (c *client) remoteDeleteCandidate(
	ctx context.Context, repoPath, remote, name, reason string,
) (branchInfo, bool) {
	if remote == "" {
		remote = DefaultRemoteName
	}
	sha := c.fullRefSHA(ctx, repoPath, "refs/remotes/"+remote+"/"+name)
	if sha == "" {
		sha = c.fullRefSHA(ctx, repoPath, remote+"/"+name)
	}
	if sha == "" {
		return branchInfo{}, false
	}
	return branchInfo{name: name, reason: reason, location: branchLocationRemote, sha: sha}, true
}

func (c *client) fullRefSHA(ctx context.Context, repoPath, ref string) string {
	sha, err := c.executor.RunOutput(ctx, repoPath, "rev-parse", "--verify", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sha)
}

// firstField returns the first whitespace-separated token of the first
// non-empty line, which for ls-remote is the object id.
func firstField(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			return fields[0]
		}
	}

	return ""
}

// IsRemoteHeadRefusal recognizes the one remote-delete failure that is not a
// fault to report but a step the operator has not taken yet: the branch is still
// where the remote's HEAD points. A duplicate default branch is the common shape
// of the problem --non-canonical exists to clean up, so the raw git text —
// several lines about receive.denyDeleteCurrent, or a forge's own wording —
// would bury the only thing worth acting on.
//
// It lives here rather than in pkg/branch because both cleanup paths need the
// same wording and the dependency runs branch → repository.
func IsRemoteHeadRefusal(stderr string) bool {
	lowered := strings.ToLower(stderr)

	return strings.Contains(lowered, "refusing to delete the current branch") ||
		strings.Contains(lowered, "deletion of the current branch prohibited") ||
		strings.Contains(lowered, "default branch")
}

func (c *client) deleteCleanupBranch(ctx context.Context, repoPath, remote string, b branchInfo) error {
	if b.location == branchLocationRemote {
		return c.deleteCleanupRemoteBranch(ctx, repoPath, remote, b)
	}

	if needsCanonicalTipCheck(b) {
		// This local candidate was measured against the remote-tracking copy of
		// the canonical branch, because the clone has no local copy of its own.
		// That ref is a cache, and -D below removes the branch reflog along with
		// the branch: a local trunk ahead of its own remote, authorized by a
		// canonical branch rewound since the last fetch, leaves its commits on
		// no ref at all.
		//
		// collectCleanupCandidates' caller has usually asked this already, so
		// the answer is normally settled before --dry-run reports anything.
		// It is asked again here because a caller can reach this function
		// directly, and the last thing before `branch -D` is not the place to
		// assume someone upstream checked.
		if err := c.requireCurrentCanonicalTip(ctx, repoPath, remote, b); err != nil {
			return err
		}
	}

	deleteFlag := "-d"
	if b.reason == "stale" || b.reason == "gone" || b.reason == nonCanonicalReason {
		// -D for non-canonical is not a relaxation. git's -d asks whether the
		// branch is merged into HEAD or its upstream, which is a different
		// question from the one already answered: is it an ancestor of the
		// declared canonical branch. Leaving -d here would reject the retirement
		// of a duplicate trunk while sitting on a third branch.
		deleteFlag = "-D"
	}
	if b.mergedInto != "" && b.sha != "" {
		// The same mismatch as above: a branch merged on the server is in
		// origin/main while HEAD is still behind, and -d refuses it.
		deleteFlag = "-D"
	}
	if deleteFlag == "-D" && b.sha != "" {
		// -D turns git's own check off, so ask once more for the tip that was
		// shown, and for a merged branch what made it a candidate.
		if err := RequireUnmoved(ctx, c.executor, repoPath, b.name, b.sha, b.mergedInto); err != nil {
			return err
		}
	}

	// Without this a refused -d comes with advice to use -D.
	result, err := c.executor.Run(ctx, repoPath, "-c", "advice.forceDeleteBranch=false", "branch", deleteFlag, b.name)
	if err != nil {
		return fmt.Errorf("delete local %s: %w", b.name, err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("delete local %s: %s", b.name, gitFailureReason(result.Stderr))
	}

	return nil
}

// deleteCleanupRemoteBranch pushes a leased deletion, then re-checks the remote.
//
// The re-check exists because a lease can fail for a reason that is not a
// refusal: someone else may have deleted the branch first, which is the outcome
// we wanted. Anything else is reported, with the default-branch refusal given
// the one wording an operator can act on.
func (c *client) deleteCleanupRemoteBranch(ctx context.Context, repoPath, remote string, b branchInfo) error {
	if remote == "" {
		remote = DefaultRemoteName
	}
	if b.sha == "" {
		return fmt.Errorf("delete %s/%s: no remote-tracking SHA to lease against", remote, b.name)
	}

	if needsCanonicalTipCheck(b) {
		// The one classification allowed past the built-in protected-name list
		// is also the one whose authorization lives on another branch. Confirm
		// that branch has not moved before firing — again, if the pre-dry-run
		// screen already did: this is the last gate before an irreversible push.
		if err := c.requireCurrentCanonicalTip(ctx, repoPath, remote, b); err != nil {
			return err
		}
	}

	ref := "refs/heads/" + b.name
	lease := "--force-with-lease=" + ref + ":" + b.sha

	result, err := c.executor.RunWithEnv(ctx, repoPath, nonInteractiveEnv, "push", lease, remote, ":"+ref)
	if err == nil && result != nil && result.ExitCode == 0 {
		return nil
	}

	// The refusal is classified from the whole of git's output, not from its
	// first line: the phrase worth matching ("default branch",
	// receive.denyDeleteCurrent) arrives several lines into the block.
	stderr := ""
	if result != nil {
		stderr = result.Stderr
	}
	if strings.TrimSpace(stderr) == "" && err != nil {
		stderr = err.Error()
	}

	heads, lsErr := c.executor.RunWithEnv(ctx, repoPath, nonInteractiveEnv, "ls-remote", "--heads", remote, b.name)
	if lsErr == nil && heads != nil && heads.ExitCode == 0 && strings.TrimSpace(heads.Stdout) == "" {
		// The branch is gone from the remote, whoever removed it.
		return nil
	}

	if IsRemoteHeadRefusal(stderr) {
		return fmt.Errorf(
			"leased remote delete %s/%s: refused because it is still %s's default branch"+
				" — repoint the default branch first, then re-run",
			remote, b.name, remote,
		)
	}

	return fmt.Errorf("leased remote delete %s/%s: %s", remote, b.name, gitFailureReason(stderr))
}

// gitFailureReason puts git's whole explanation on the one line a bulk summary
// has room for. The first line alone is not enough: a rejected push starts with
// "To <url>" and gives the reason after it.
func gitFailureReason(stderr string) string {
	if summary := gitStderrSummary(stderr); summary != "" {
		return summary
	}
	return "unknown error"
}

func recordCleanupBranches(result *RepositoryCleanupResult, branches []branchInfo, remote string) {
	seen := make(map[string]bool)
	for _, b := range branches {
		entry := b.entry()
		if b.location == branchLocationRemote {
			entry.Remote = remote
		}
		result.Branches = append(result.Branches, entry)
		if seen[b.name] {
			continue
		}
		seen[b.name] = true
		result.DeletedBranches = append(result.DeletedBranches, b.name)
	}
}

// branchInfo holds branch name, deletion reason, and where the ref lives.
type branchInfo struct {
	name     string
	reason   string // "merged", "stale", "gone", "superseded", "non-canonical"
	location string // "local", "remote"
	sha      string // full classified tip; leases a remote delete, pins a confirmed one

	// canonical and canonicalSHA record what a non-canonical retirement was
	// justified by: the declared branch, and the cached tip the ancestry was
	// actually measured against. A remote delete re-checks that tip against the
	// remote before it fires, because --force-with-lease covers only the branch
	// being deleted and says nothing about the one that authorized it.
	canonical    string
	canonicalSHA string

	// targetRef and targetSHA are the same measurement stated for the operator
	// rather than for the delete gate. canonical above is deliberately empty
	// when the ancestry was measured against a ref this clone owns — that
	// emptiness is how the gate knows the network check can be skipped — so it
	// cannot double as the label. Reusing it would make the display say
	// "measured against nothing" in precisely the safe case.
	targetRef string
	targetSHA string

	// mergedInto is the protected branch that holds a local merged candidate. The
	// delete asks about it again instead of leaving the question to git, which
	// looks elsewhere. Empty leaves git's own check in charge.
	mergedInto string
}

func (b branchInfo) entry() CleanupBranchEntry {
	return CleanupBranchEntry{
		Name:      b.name,
		Reason:    b.reason,
		Location:  b.location,
		Kind:      BotKind(b.name),
		TargetRef: b.targetRef,
		TargetSHA: b.targetSHA,
		Tip:       b.sha,
	}
}

// withLocalTips records where each local candidate points. Remote candidates
// already carry the tip their delete is leased against.
func (c *client) withLocalTips(ctx context.Context, repoPath string, branches []branchInfo) []branchInfo {
	for i := range branches {
		if branches[i].location == branchLocationLocal {
			branches[i].sha = c.fullRefSHA(ctx, repoPath, "refs/heads/"+branches[i].name)
		}
	}
	return branches
}

// landedReason reports whether a cleanup reason says the branch's commits are on
// another branch. Losing that between confirmation and deletion is what makes a
// changed reason dangerous. Any other change, such as a stale branch that a fetch
// shows to be merged, deletes nothing the operator did not agree to lose.
func landedReason(reason string) bool {
	return reason == "merged" || reason == nonCanonicalReason
}

// keepConfirmed reduces candidates to those the operator approved. The run
// classifies branches again after the confirmation, and a branch that became
// eligible in between was never shown. A confirmed branch that is no longer what
// was shown is a failure rather than a silent skip: its deletion was asked for,
// but a moved tip holds commits the operator did not know about, a branch shown
// as merged may no longer be, and another remote is another branch.
func keepConfirmed(candidates []branchInfo, confirmed []CleanupBranchEntry, remote string) (kept []branchInfo, moved []CleanupFailureEntry, unconfirmed int) {
	type ref struct{ name, location string }
	shown := make(map[ref]CleanupBranchEntry, len(confirmed))
	for _, e := range confirmed {
		shown[ref{e.Name, e.Location}] = e
	}
	for _, b := range candidates {
		e, ok := shown[ref{b.name, b.location}]
		if !ok {
			unconfirmed++
			continue
		}
		var change string
		switch {
		case b.location == branchLocationRemote && e.Remote != remote:
			change = fmt.Sprintf("confirmed on remote %q, now on %q", e.Remote, remote)
		case e.Tip == "" || e.Tip != b.sha:
			change = "changed since it was confirmed"
		case landedReason(e.Reason) && !landedReason(b.reason):
			change = fmt.Sprintf("confirmed as %s, now %s", e.Reason, b.reason)
		default:
			kept = append(kept, b)
			continue
		}
		moved = append(moved, CleanupFailureEntry{
			Name: b.name, Reason: b.reason, Location: b.location,
			Error: change + "; run again to review it",
		})
	}
	return kept, moved, unconfirmed
}

// droppedConfirmed reports approved branches that still exist but are neither
// candidates nor already reported in failed. keepConfirmed cannot see them: a
// merged branch that gains a commit is no longer merged, so it never becomes a
// candidate again.
func (c *client) droppedConfirmed(
	ctx context.Context, repoPath string,
	confirmed []CleanupBranchEntry, candidates []branchInfo, failed []CleanupFailureEntry,
) []CleanupFailureEntry {
	var dropped []CleanupFailureEntry
	for _, e := range confirmed {
		if containsBranch(candidates, e.Name, e.Location) || slices.ContainsFunc(failed, func(f CleanupFailureEntry) bool {
			return f.Name == e.Name && f.Location == e.Location
		}) {
			continue
		}
		ref := "refs/heads/" + e.Name
		if e.Location == branchLocationRemote {
			ref = "refs/remotes/" + remoteRef(e.Remote, e.Name)
		}
		if c.fullRefSHA(ctx, repoPath, ref) == "" {
			continue // already deleted, which is what was asked for
		}
		dropped = append(dropped, CleanupFailureEntry{
			Name: e.Name, Reason: e.Reason, Location: e.Location,
			Error: "no longer eligible since it was confirmed; run again to review it",
		})
	}
	return dropped
}

// unconfirmedNote mentions branches keepConfirmed left alone, or is empty.
func unconfirmedNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d more became eligible after the confirmation and were kept)", n)
}

// containsBranch reports whether name is already scheduled at location.
func containsBranch(list []branchInfo, name, location string) bool {
	for _, b := range list {
		if b.name == name && b.location == location {
			return true
		}
	}
	return false
}
