// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

// targetCheckout adds a worktree with develop checked out. It stands for the
// owner's primary checkout of the integration branch.
func targetCheckout(t *testing.T, fx *testutil.WorktreeOrigin) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "target")
	runGit(t, fx.Clone, "worktree", "add", dir, "develop")
	return dir
}

// assertTargetCheckout asserts that one reported target worktree is the
// checkout at dir on the fixture's target branch develop, at head and in
// state. Git may print the path with its symlinks resolved, so the two are
// compared as files.
func assertTargetCheckout(t *testing.T, got TargetWorktree, dir, head, state string) {
	t.Helper()
	want, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat %s: %v", dir, err)
	}
	info, err := os.Stat(got.Path)
	if err != nil || !os.SameFile(want, info) {
		t.Fatalf("target worktree path = %q, want %s", got.Path, dir)
	}
	if got.Branch != "develop" || got.Head != head || got.State != state {
		t.Fatalf("target worktree = %+v, want develop at %s, %s", got, head, state)
	}
}

func TestRun_FastForwardsCheckedOutTargetWithoutReportFlag(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "dev/*")
	target := targetCheckout(t, fx)

	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{
		CheckOptions: CheckOptions{RepoPath: fx.Worktree, Branch: "dev/actor/feat/task"},
	})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, FormatRun(report))
	}
	if !report.Integrated || report.Reclaim.Incomplete() {
		t.Fatalf("want a complete integration:\n%s", FormatRun(report))
	}
	if got := gitOutput(t, target, "rev-parse", "HEAD"); got != report.SHA {
		t.Fatalf("target checkout HEAD = %s, want the default fast-forward to %s", got, report.SHA)
	}
	if len(report.TargetWorktrees) != 0 || report.TargetWorktreesError != "" {
		t.Fatalf("a default run must not report target worktrees: %+v", report)
	}
	// The prefix without its space also covers the TARGET WORKTREES error
	// line of a listing that failed.
	for _, line := range report.Printed {
		if strings.HasPrefix(line, "TARGET WORKTREE") {
			t.Fatalf("a default run must not print a target worktree line: %s", line)
		}
	}
}

func TestRun_ReportTargetWorktreesLeavesTargetCheckoutUntouched(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "dev/*")
	target := targetCheckout(t, fx)
	base := gitOutput(t, target, "rev-parse", "HEAD")

	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{
		CheckOptions:          CheckOptions{RepoPath: fx.Worktree, Branch: "dev/actor/feat/task"},
		ReportTargetWorktrees: true,
	})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, FormatRun(report))
	}
	if !report.Integrated || report.Reclaim.Incomplete() {
		t.Fatalf("want a complete integration and reclaim:\n%s", FormatRun(report))
	}
	if got := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/develop"); got != report.SHA {
		t.Fatalf("remote target = %s, want the integrated %s", got, report.SHA)
	}
	if got := gitOutput(t, target, "rev-parse", "HEAD"); got != base {
		t.Fatalf("target checkout HEAD = %s, want it left at %s", got, base)
	}
	if report.TargetWorktreesError != "" || len(report.TargetWorktrees) != 1 {
		t.Fatalf("target worktrees = %+v, %q; want the one checkout", report.TargetWorktrees, report.TargetWorktreesError)
	}
	assertTargetCheckout(t, report.TargetWorktrees[0], target, base, TargetWorktreeLagging)
	var lagging string
	for _, line := range report.Printed {
		if strings.HasPrefix(line, "TARGET WORKTREE lagging: ") {
			lagging = line
		}
	}
	if !strings.Contains(lagging, "(develop at "+base[:12]+")") {
		t.Fatalf("lagging line = %q, want the checkout at %s", lagging, base)
	}
	// The command names the integrated commit, and a path the shell would
	// read is quoted.
	command := " git -C " + shellWord(report.TargetWorktrees[0].Path) + " merge --ff-only " + report.SHA
	if !strings.HasSuffix(lagging, command) {
		t.Fatalf("lagging line = %q, want it to end with %q", lagging, command)
	}
	if got := RunExitCode(report, err); got != RunExitOK {
		t.Fatalf("exit code = %d, want %d", got, RunExitOK)
	}

	data, err := json.Marshal(BuildRunProtocol(report, nil, RunExitOK))
	if err != nil {
		t.Fatal(err)
	}
	var decoded RunProtocol
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.TargetWorktrees) != 1 || decoded.TargetWorktreesError != "" {
		t.Fatalf("run document target worktrees = %+v, %q; document: %s", decoded.TargetWorktrees, decoded.TargetWorktreesError, data)
	}
	assertTargetCheckout(t, decoded.TargetWorktrees[0], target, base, TargetWorktreeLagging)

	// The foreground fast-forward the line names brings the checkout current.
	runGit(t, target, "merge", "--ff-only", report.SHA)
	observed, err := observeTargetWorktrees(context.Background(), newGitRepo(gitcmd.NewExecutor(), fx.Clone), "develop", report.SHA)
	if err != nil || len(observed) != 1 {
		t.Fatalf("observe after the foreground fast-forward = %+v, %v", observed, err)
	}
	assertTargetCheckout(t, observed[0], target, report.SHA, TargetWorktreeCurrent)
}

func TestRun_ReportTargetWorktreesIgnoresDirtyTargetCheckout(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "dev/*")
	target := targetCheckout(t, fx)
	base := gitOutput(t, target, "rev-parse", "HEAD")
	// The task commit adds task.txt. A merge into this checkout would
	// overwrite the untracked file, so Git refuses it.
	writeFile(t, target, "task.txt", "local edit\n")

	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{
		CheckOptions:          CheckOptions{RepoPath: fx.Worktree, Branch: "dev/actor/feat/task"},
		ReportTargetWorktrees: true,
	})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, FormatRun(report))
	}
	if !report.Integrated || report.Reclaim.Incomplete() {
		t.Fatalf("want a complete integration and reclaim:\n%s", FormatRun(report))
	}
	if got := RunExitCode(report, err); got != RunExitOK {
		t.Fatalf("exit code = %d, want %d", got, RunExitOK)
	}
	if got := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/develop"); got != report.SHA {
		t.Fatalf("remote target = %s, want the integrated %s", got, report.SHA)
	}
	if got := gitOutput(t, target, "rev-parse", "HEAD"); got != base {
		t.Fatalf("target checkout HEAD = %s, want it left at %s", got, base)
	}
	if report.TargetWorktreesError != "" || len(report.TargetWorktrees) != 1 {
		t.Fatalf("target worktrees = %+v, %q; want the one checkout", report.TargetWorktrees, report.TargetWorktreesError)
	}
	assertTargetCheckout(t, report.TargetWorktrees[0], target, base, TargetWorktreeLagging)
	if body, readErr := os.ReadFile(filepath.Join(target, "task.txt")); readErr != nil || string(body) != "local edit\n" {
		t.Fatalf("target checkout file = %q, %v; want it left alone", body, readErr)
	}
}

// TestRun_DirtyTargetCheckoutLeavesDefaultReclaimIncomplete records what a
// run without --report-target-worktrees does to the same checkout: the push
// is done, the local fast-forward is refused, and reclaim never starts.
func TestRun_DirtyTargetCheckoutLeavesDefaultReclaimIncomplete(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "dev/*")
	target := targetCheckout(t, fx)
	base := gitOutput(t, target, "rev-parse", "HEAD")
	writeFile(t, target, "task.txt", "local edit\n")

	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{
		CheckOptions: CheckOptions{RepoPath: fx.Worktree, Branch: "dev/actor/feat/task"},
	})
	if err == nil || !strings.Contains(err.Error(), "remote integrated but local target worktree failed") || !strings.Contains(err.Error(), "task.txt") {
		t.Fatalf("Run error = %v, want the refused local fast-forward", err)
	}
	if report == nil || !report.Integrated {
		t.Fatalf("the push must be done before the local step: %+v", report)
	}
	if got := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/develop"); got != report.SHA {
		t.Fatalf("remote target = %s, want the integrated %s", got, report.SHA)
	}
	if got := gitOutput(t, target, "rev-parse", "HEAD"); got != base {
		t.Fatalf("a refused fast-forward moved the checkout to %s", got)
	}
	if len(report.Reclaim.Failed) != 1 || !strings.HasPrefix(report.Reclaim.Failed[0], "fast-forward local target worktree: ") {
		t.Fatalf("reclaim failures = %v", report.Reclaim.Failed)
	}
	if got := RunExitCode(report, err); got != RunExitReclaimIncomplete {
		t.Fatalf("exit code = %d, want %d", got, RunExitReclaimIncomplete)
	}
	if _, statErr := os.Stat(fx.Worktree); statErr != nil {
		t.Fatalf("task worktree = %v; reclaim must not have run", statErr)
	}
	if !report.checkDurationMeasured || report.reclaimDurationMeasured {
		t.Fatalf("measured check %t reclaim %t, want only Check", report.checkDurationMeasured, report.reclaimDurationMeasured)
	}
	protocol := BuildRunProtocol(report, err, RunExitReclaimIncomplete)
	if protocol.CheckDurationMS == nil || protocol.ReclaimDurationMS != nil {
		t.Fatalf("protocol check %v reclaim %v, want check only", protocol.CheckDurationMS, protocol.ReclaimDurationMS)
	}
	if protocol.IntegrationDurationMS != int(report.IntegrationDuration.Milliseconds()) {
		t.Fatalf("integration_duration_ms = %d, want the integration clock %d", protocol.IntegrationDurationMS, report.IntegrationDuration.Milliseconds())
	}
}

func TestObserveTargetWorktrees_RelatesEachTargetCheckout(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "dev/*")
	target := targetCheckout(t, fx)
	base := gitOutput(t, target, "rev-parse", "HEAD")
	tip := gitOutput(t, fx.Worktree, "rev-parse", "HEAD")
	ctx := context.Background()
	g := newGitRepo(gitcmd.NewExecutor(), fx.Clone)

	// Before the integration the checkout leads to the task tip.
	lagging, err := observeTargetWorktrees(ctx, g, "develop", tip)
	if err != nil || len(lagging) != 1 {
		t.Fatalf("observe lagging = %+v, %v", lagging, err)
	}
	assertTargetCheckout(t, lagging[0], target, base, TargetWorktreeLagging)

	runGit(t, target, "merge", "--ff-only", tip)
	current, err := observeTargetWorktrees(ctx, g, "develop", tip)
	if err != nil || len(current) != 1 {
		t.Fatalf("observe current = %+v, %v", current, err)
	}
	assertTargetCheckout(t, current[0], target, tip, TargetWorktreeCurrent)

	// A local commit on the target no longer leads to the integrated tip.
	writeFile(t, target, "local.txt", "local\n")
	runGit(t, target, "add", "local.txt")
	runGit(t, target, "commit", "-m", "local")
	diverged := gitOutput(t, target, "rev-parse", "HEAD")
	unknown, err := observeTargetWorktrees(ctx, g, "develop", tip)
	if err != nil || len(unknown) != 1 {
		t.Fatalf("observe diverged = %+v, %v", unknown, err)
	}
	assertTargetCheckout(t, unknown[0], target, diverged, TargetWorktreeUnknown)

	// Only the named branch is reported: the task branch was not listed for
	// develop, and a branch nobody has checked out is empty.
	none, err := observeTargetWorktrees(ctx, g, "release/none", tip)
	if err != nil || len(none) != 0 {
		t.Fatalf("observe release/none = %+v, %v; want none", none, err)
	}
	main, err := observeTargetWorktrees(ctx, g, "main", tip)
	if err != nil || len(main) != 1 {
		t.Fatalf("observe main = %+v, %v; want the main checkout", main, err)
	}
	if main[0].Branch != "main" || main[0].State != TargetWorktreeLagging {
		t.Fatalf("main checkout = %+v, want it lagging behind the task tip", main[0])
	}
}

func TestReportTargetWorktrees_ReportsListingFailure(t *testing.T) {
	t.Parallel()
	report := &RunReport{}
	// A directory that is not a repository cannot list worktrees.
	reportTargetWorktrees(context.Background(), newGitRepo(gitcmd.NewExecutor(), t.TempDir()), report, "develop", "0123456789abcdef")
	if !strings.Contains(report.TargetWorktreesError, "listing worktrees failed") || len(report.TargetWorktrees) != 0 {
		t.Fatalf("report = %+v, want a listing failure", report)
	}
	// The error of the whole listing does not open like the state of one
	// checkout.
	want := "TARGET WORKTREES error: " + report.TargetWorktreesError
	if !slices.Equal(report.Printed, []string{want}) {
		t.Fatalf("printed = %q, want %q", report.Printed, want)
	}
}

func TestBuildRunProtocol_TargetWorktreesAreAdditive(t *testing.T) {
	t.Parallel()
	plain, err := json.Marshal(BuildRunProtocol(&RunReport{}, nil, RunExitOK))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "target_worktrees") {
		t.Fatalf("a run without target worktrees must omit both fields: %s", plain)
	}
	listed, err := json.Marshal(BuildRunProtocol(&RunReport{TargetWorktrees: []TargetWorktree{
		{Path: "/repo", Branch: "develop", Head: "abc", State: TargetWorktreeLagging},
	}}, nil, RunExitOK))
	if err != nil {
		t.Fatal(err)
	}
	if want := `"target_worktrees":[{"path":"/repo","branch":"develop","head":"abc","state":"lagging"}]`; !strings.Contains(string(listed), want) {
		t.Fatalf("run document = %s, want %s", listed, want)
	}
	failed, err := json.Marshal(BuildRunProtocol(&RunReport{TargetWorktreesError: "listing worktrees failed: boom"}, nil, RunExitOK))
	if err != nil {
		t.Fatal(err)
	}
	if want := `"target_worktrees_error":"listing worktrees failed: boom"`; !strings.Contains(string(failed), want) {
		t.Fatalf("run document = %s, want %s", failed, want)
	}
}

func TestTargetWorktreeLines_NamesTheIntegratedCommit(t *testing.T) {
	t.Parallel()
	lines := targetWorktreeLines([]TargetWorktree{
		{Path: "/repo/primary checkout", Branch: "develop", Head: "1111111111111111", State: TargetWorktreeLagging},
		{Path: "/repo/other", Branch: "develop", Head: "abcdefabcdefabcdef", State: TargetWorktreeCurrent},
		{Path: "/repo/third", Branch: "develop", Head: "0123456789abcdef", State: TargetWorktreeUnknown},
	}, "2222222222222222")
	want := []string{
		`TARGET WORKTREE lagging: /repo/primary checkout (develop at 111111111111); fast-forward it in its own checkout: git -C '/repo/primary checkout' merge --ff-only 2222222222222222`,
		"TARGET WORKTREE current: /repo/other (develop at abcdefabcdef)",
		"TARGET WORKTREE unknown: /repo/third (develop at 0123456789ab) does not lead to the integrated commit; inspect it in its own checkout",
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
	if got := targetWorktreeLines(nil, "2222222222222222"); len(got) != 0 {
		t.Fatalf("no target worktree printed %q", got)
	}
}

func TestShellWord(t *testing.T) {
	t.Parallel()
	for word, want := range map[string]string{
		"/repo/primary-checkout_1.2:3+4@5": "/repo/primary-checkout_1.2:3+4@5",
		"/repo/primary checkout":           `'/repo/primary checkout'`,
		"it's":                             `'it'\''s'`,
		"":                                 `''`,
	} {
		if got := shellWord(word); got != want {
			t.Fatalf("shellWord(%q) = %q, want %q", word, got, want)
		}
	}
}
