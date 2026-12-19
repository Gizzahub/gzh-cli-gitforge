// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"fmt"
	"strings"
)

// States of a checked-out target worktree relative to the integrated commit.
const (
	// TargetWorktreeCurrent: its HEAD is the integrated commit.
	TargetWorktreeCurrent = "current"
	// TargetWorktreeLagging: the integrated commit descends from its HEAD, so
	// its owner can fast-forward it.
	TargetWorktreeLagging = "lagging"
	// TargetWorktreeUnknown: its HEAD does not lead to the integrated commit,
	// or the ancestry could not be read.
	TargetWorktreeUnknown = "unknown"
)

// TargetWorktree is one worktree that has the target branch checked out,
// observed by a run that reports target worktrees instead of updating them.
type TargetWorktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Head   string `json:"head"`
	State  string `json:"state"`
}

// observeTargetWorktrees lists the worktrees that have targetName checked out
// and relates each HEAD to sourceSHA. It only reads. A checked-out working
// tree belongs to whoever works in it: its filters, hooks and uncommitted
// files are theirs to apply in the foreground.
func observeTargetWorktrees(ctx context.Context, g gitRepo, targetName, sourceSHA string) ([]TargetWorktree, error) {
	trees, err := g.listWorktrees(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing worktrees failed: %w", err)
	}
	var out []TargetWorktree
	for _, wt := range trees {
		if wt.Branch != targetName {
			continue
		}
		out = append(out, TargetWorktree{
			Path:   wt.Path,
			Branch: wt.Branch,
			Head:   wt.Head,
			State:  targetWorktreeState(ctx, g, wt.Head, sourceSHA),
		})
	}
	return out, nil
}

// targetWorktreeState names how head relates to the integrated commit. An
// ancestry that cannot be read is not guessed: it is unknown.
func targetWorktreeState(ctx context.Context, g gitRepo, head, sourceSHA string) string {
	if head == sourceSHA {
		return TargetWorktreeCurrent
	}
	lagging, err := g.isAncestor(ctx, head, sourceSHA)
	if err != nil || !lagging {
		return TargetWorktreeUnknown
	}
	return TargetWorktreeLagging
}

// targetWorktreesErrorPrefix opens the human line of a listing that failed.
// It is not a state line: TARGET WORKTREE names one checkout, and an error
// line that borrowed a state would read as a checkout.
const targetWorktreesErrorPrefix = "TARGET WORKTREES error: "

// reportTargetWorktrees records the checked-out target worktrees of a run
// that reports them, without touching any. A listing that fails is part of
// the report, not a failed integration: the push is done, and the caller
// learns what was not observed.
func reportTargetWorktrees(ctx context.Context, g gitRepo, report *RunReport, targetName, sourceSHA string) {
	trees, err := observeTargetWorktrees(ctx, g, targetName, sourceSHA)
	if err != nil {
		report.TargetWorktreesError = err.Error()
		report.Printed = append(report.Printed, targetWorktreesErrorPrefix+err.Error())
		return
	}
	report.TargetWorktrees = trees
	report.Printed = append(report.Printed, targetWorktreeLines(trees, sourceSHA)...)
}

// targetWorktreeLines renders the human report of the target worktrees
// relative to the integrated commit. No checked-out target worktree prints
// nothing.
func targetWorktreeLines(trees []TargetWorktree, integratedSHA string) []string {
	lines := make([]string, 0, len(trees))
	for _, wt := range trees {
		at := fmt.Sprintf("%s (%s at %s)", wt.Path, wt.Branch, abbreviatedCommit(wt.Head))
		switch wt.State {
		case TargetWorktreeCurrent:
			lines = append(lines, "TARGET WORKTREE current: "+at)
		case TargetWorktreeLagging:
			lines = append(lines, fmt.Sprintf("TARGET WORKTREE lagging: %s; fast-forward it in its own checkout: git -C %s merge --ff-only %s", at, shellWord(wt.Path), integratedSHA))
		default:
			lines = append(lines, "TARGET WORKTREE unknown: "+at+" does not lead to the integrated commit; inspect it in its own checkout")
		}
	}
	return lines
}

// abbreviatedCommit shortens a commit for a human report line. A value that
// is not a full object name is printed as it is.
func abbreviatedCommit(sha string) string {
	if len(sha) < 12 {
		return sha
	}
	return sha[:12]
}

// shellWord quotes one argument of a printed shell command when a character
// in it would be read by the shell, such as a space in a path. A plain word
// is printed as it is.
func shellWord(word string) string {
	if word == "" {
		return "''"
	}
	for _, r := range word {
		if isShellPlain(r) {
			continue
		}
		return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
	}
	return word
}

// isShellPlain reports that the shell reads r as part of one plain word.
func isShellPlain(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
		strings.ContainsRune("-_/.:=+@", r)
}
