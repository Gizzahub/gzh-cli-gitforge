// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

func TestReceiptRepositoryIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Git interceptor uses a Unix shell script")
	}
	f := newCleanupRetryFX(t, "@true")
	trace := filepath.Join(t.TempDir(), "calls")
	t.Setenv("GITFORGE_IDENTITY_TRACE", trace)
	f.interceptGit(t, `
if [[ "$1" == rev-parse ]]; then
  printf '%s\n' "$*" >> "$GITFORGE_IDENTITY_TRACE"
fi`)
	_, err := QueryReceipt(t.Context(), f.exec, ReceiptOptions{RepoPath: f.fx.Worktree, ExecutionID: f.execution.ExecutionID})
	if !errors.Is(err, ErrCleanupReceiptMissing) {
		t.Fatalf("receipt query: %v", err)
	}
	raw, err := os.ReadFile(trace)
	if err != nil || string(raw) != "rev-parse --path-format=absolute --show-toplevel --git-common-dir\n" {
		t.Fatalf("repository probes: %q %v", raw, err)
	}
}

func TestReceiptPathsRequireCompleteIdentity(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "work tree")
	common := filepath.Join(base, "primary", ".git")
	gotRoot, gotCommon, err := parseReceiptPaths(root + "\n" + common + "\n")
	if err != nil || gotRoot != root || gotCommon != common {
		t.Fatalf("repository paths: %q %q %v", gotRoot, gotCommon, err)
	}
	for _, raw := range []string{"", root + "\n", root + "\n" + common, root + "\n.git\n", root + "\n" + common + "\nextra\n"} {
		if _, _, err := parseReceiptPaths(raw); err == nil {
			t.Fatalf("accepted incomplete or ambiguous identity: %q", raw)
		}
	}
}

func TestBranchPairIdentity(t *testing.T) {
	f := newCleanupRetryFX(t, "@true")
	g := newGitRepo(f.exec, f.fx.Worktree)
	for _, common := range []bool{false, true} {
		want := f.taskSHA
		if common {
			want = f.common
		}
		first, branch, err := g.branchPair(t.Context(), common)
		if err != nil || first != want || branch != f.taskBranch {
			t.Fatalf("pair: %q %q %v", first, branch, err)
		}
	}
	for _, raw := range []string{"", "short\nbranch\n", f.taskSHA + "\nbranch", f.taskSHA + "\nbranch\nextra\n", f.taskSHA + "\n\n"} {
		if _, _, err := parseBranchPair(raw, false); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	if _, _, err := parseBranchPair("relative\nbranch\n", true); err == nil {
		t.Fatal("relative common directory")
	}
}

func TestExplicitGateSelectsCommittedIntegration(t *testing.T) {
	f := newCleanupRetryFX(t, "@true")
	g := newGitRepo(f.exec, f.fx.Worktree)
	runGit(t, f.fx.Worktree, "symbolic-ref", "refs/remotes/"+f.fx.Remote+"/HEAD", "refs/remotes/"+f.fx.Remote+"/main")
	plan, err := resolveTarget(t.Context(), g, f.exec, CheckOptions{Target: f.target, NoFetch: true, IntegrationConfig: []string{"wrong"}, gateOnDefaultBranchDeclaration: true})
	if err != nil || plan.Integration.Name != "develop" || len(plan.gateIntegration) == 0 {
		t.Fatalf("committed gate: %+v %v", plan, err)
	}
}
