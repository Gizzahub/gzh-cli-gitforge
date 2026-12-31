// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReclaimHeadsRequiresExactPair(t *testing.T) {
	const task = "refs/heads/dev/topic"
	const target = "refs/heads/develop"
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	first, second := a+"\t"+task+"\n", b+"\t"+target+"\n"
	for _, raw := range []string{first + second, second + first} {
		source, tip, err := reclaimHeads(raw, task, target)
		if err != nil || source != a || tip != b {
			t.Fatalf("pair: %q %q %v", source, tip, err)
		}
	}
	for _, raw := range []string{"", first, second, first + second + first, first + second + "extra", first + "bad\t" + target, first + second + b + "\trefs/heads/other", first + strings.Repeat("0", 40) + "\t" + target} {
		if _, _, err := reclaimHeads(raw, task, target); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}

func TestPinnedRunRemoteReads(t *testing.T) {
	f := newCleanupRetryFX(t, "@true")
	trace := filepath.Join(t.TempDir(), "calls")
	t.Setenv("GITFORGE_READ_TRACE", trace)
	f.interceptGit(t, `
case "$1" in
 fetch) echo refresh >> "$GITFORGE_READ_TRACE";;
 ls-remote)
 if [[ "$*" == *"refs/heads/dev/claude/x1 refs/heads/develop"* ]]; then
 echo inventory >> "$GITFORGE_READ_TRACE"
 elif [[ "${!#}" == "refs/heads/dev/claude/x1" ]]; then
 echo proof >> "$GITFORGE_READ_TRACE"
 fi;;
esac`)
	opts := CheckOptions{RepoPath: f.fx.Worktree, Target: f.target, ExpectSource: f.taskSHA, ExpectTarget: gitOutput(t, f.fx.Clone, "rev-parse", f.taskSHA+"^")}
	report, err := Run(t.Context(), f.exec, RunOptions{CheckOptions: opts, Execution: &f.execution})
	if err != nil || !report.Integrated || report.Reclaim.Incomplete() {
		t.Fatalf("run: %v %+v", err, report)
	}
	raw, err := os.ReadFile(trace)
	if err != nil || string(raw) != "refresh\nrefresh\ninventory\nproof\n" {
		t.Fatalf("unexpected remote reads: %q %v", raw, err)
	}
}

func TestCrossMergeOnlyDivergentRefs(t *testing.T) {
	f := newCleanupRetryFX(t, "@true")
	dir := f.fx.Clone
	runGit(t, dir, "update-ref", "refs/remotes/origin/same", f.taskSHA)
	runGit(t, dir, "update-ref", "refs/remotes/origin/older", f.taskSHA+"^")
	writeRepoFile(t, dir, "other.txt", "independent\n")
	runGit(t, dir, "add", "other.txt")
	runGit(t, dir, "commit", "-m", "other work")
	runGit(t, dir, "update-ref", "refs/remotes/origin/other", "HEAD")
	items := checkOtherBranches(t.Context(), newGitRepo(f.exec, dir), TargetPlan{Remote: "origin", Target: "origin/develop", DefaultRef: "origin/main", BranchSHA: f.taskSHA})
	if len(items) != 1 || items[0].Name != "cross-merge origin/other" || items[0].Status != checkPass {
		t.Fatalf("cross merge: %+v", items)
	}
}
