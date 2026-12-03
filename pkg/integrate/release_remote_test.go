// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

// releaseRemoteFixture is the CE run-release shape: the primary checkout is
// on the default branch, and the release source is the remote-tracking
// integration ref, which is never checked out and has no upstream. It
// declares no readiness contract, so its Makefile (which would fail in the
// live default-branch checkout) is never run and the git rows decide.
func releaseRemoteFixture(t *testing.T) *testutil.WorktreeOrigin {
	t.Helper()
	fx := testutil.TempWorktreeWithBareOrigin(t)
	writeRepoFile(t, fx.Clone, ".gz-git.yaml", "branch:\n  integrationBranch: develop\n")
	writeRepoFile(t, fx.Clone, "Makefile", "check:\n\t@test -f develop-only.txt\n")
	runGit(t, fx.Clone, "add", ".")
	runGit(t, fx.Clone, "commit", "-m", "declare policy")
	runGit(t, fx.Clone, "push", fx.Remote, "HEAD:refs/heads/main")
	runGit(t, fx.Worktree, "fetch", fx.Remote)
	runGit(t, fx.Worktree, "checkout", "-B", "develop", fx.Remote+"/main")
	writeRepoFile(t, fx.Worktree, "develop-only.txt", "release\n")
	runGit(t, fx.Worktree, "add", "develop-only.txt")
	runGit(t, fx.Worktree, "commit", "-m", "develop work")
	runGit(t, fx.Worktree, "push", "-u", fx.Remote, "develop")
	runGit(t, fx.Worktree, "checkout", "--detach")
	runGit(t, fx.Worktree, "branch", "-D", "develop")
	runGit(t, fx.Clone, "fetch", fx.Remote)
	return fx
}

func releaseRemoteOptions(fx *testutil.WorktreeOrigin) CheckOptions {
	return CheckOptions{
		RepoPath: fx.Clone,
		Branch:   fx.Remote + "/develop",
		Target:   fx.Remote + "/main",
		Release:  true,
	}
}

func TestRun_ReleaseCandidateRefusesSplitRemote(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	pushEndpoint := filepath.Join(t.TempDir(), "push.git")
	runGit(t, fx.Clone, "clone", "--bare", fx.Origin, pushEndpoint)
	runGit(t, fx.Clone, "remote", "set-url", "--push", fx.Remote, pushEndpoint)
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	opts.ExpectTarget = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts})
	if err == nil || !strings.Contains(err.Error(), "one fetch URL and one push URL") {
		t.Fatalf("Run = %v, want split remote refusal\n%s", err, FormatRun(report))
	}
	if got := strings.TrimSpace(gitOutput(t, fx.Clone, "ls-remote", fx.Origin, "refs/heads/main")); !strings.HasPrefix(got, opts.ExpectTarget+"\t") {
		t.Fatalf("fetch endpoint unexpectedly changed: %q", got)
	}
	if got := strings.TrimSpace(gitOutput(t, fx.Clone, "ls-remote", pushEndpoint, "refs/heads/main")); !strings.HasPrefix(got, opts.ExpectTarget+"\t") {
		t.Fatalf("push endpoint unexpectedly changed: %q", got)
	}
}

func TestCheck_ReleaseCandidateRefusesMultipleFetchURLs(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	runGit(t, fx.Clone, "remote", "set-url", "--push", fx.Remote, fx.Origin)
	runGit(t, fx.Clone, "remote", "set-url", "--add", fx.Remote, fx.Origin+"-other")
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop")
	opts.ExpectTarget = gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main")
	_, checkErr := Check(t.Context(), gitcmd.NewExecutor(), opts)
	if checkErr == nil || !strings.Contains(checkErr.Error(), "one fetch URL and one push URL") {
		t.Fatalf("Check error = %v, want ambiguous fetch URL refusal", checkErr)
	}
}

func TestRun_ReleaseCandidatePassesNamedRemoteToPrePushHook(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	executor := gitcmd.NewExecutor()
	upstream := filepath.Join(t.TempDir(), "upstream.git")
	runGit(t, fx.Clone, "clone", "--bare", fx.Origin, upstream)
	runGit(t, fx.Clone, "remote", "add", "upstream", upstream)
	runGit(t, fx.Clone, "fetch", "upstream")
	hooks := t.TempDir()
	runGit(t, fx.Clone, "config", "core.hooksPath", hooks)
	hook := []byte("#!/bin/sh\nprintf '%s\\n' \"$1\" \"$2\" >.git/release-hook-remote\n")
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), hook, 0o700); err != nil {
		t.Fatal(err)
	}
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop")
	opts.ExpectTarget = gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main")
	report, err := Run(t.Context(), executor, RunOptions{CheckOptions: opts})
	if err != nil || report.ReleaseTargetHead != opts.ExpectSource {
		t.Fatalf("release through pre-push hook: %v\n%s", err, FormatRun(report))
	}
	record, err := os.ReadFile(filepath.Join(fx.Clone, ".git", "release-hook-remote"))
	if want := fx.Remote + "\n" + fx.Origin + "\n"; err != nil || string(record) != want {
		t.Fatalf("hook observed %q, %v; want %q", record, err, want)
	}
	if got := gitOutput(t, fx.Clone, "rev-parse", "upstream/main"); got != opts.ExpectTarget {
		t.Fatalf("upstream tracking ref = %s, want %s", got, opts.ExpectTarget)
	}
	if got := gitOutput(t, upstream, "rev-parse", "refs/heads/main"); got != opts.ExpectTarget {
		t.Fatalf("upstream target = %s, want %s", got, opts.ExpectTarget)
	}
	encoded, err := json.Marshal(BuildRunProtocol(report, nil, RunExitOK))
	if err != nil || !strings.Contains(string(encoded), `"release_target_head":"`+opts.ExpectSource+`"`) {
		t.Fatalf("release protocol = %s, error %v", encoded, err)
	}
}

func TestRun_ReleaseCandidateDoesNotFastForwardAfterTargetChangesPostPush(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	opts.ExpectTarget = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	hook := filepath.Join(fx.Origin, "hooks", "post-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ngit update-ref refs/heads/main "+opts.ExpectTarget+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts})
	if err == nil || report == nil || RunExitCode(report, err) != RunExitReclaimIncomplete {
		t.Fatalf("Run = %+v, %v, want partial outcome", report, err)
	}
	if report.ReleaseTargetHead != opts.ExpectTarget {
		t.Fatalf("observed target = %q, want %q", report.ReleaseTargetHead, opts.ExpectTarget)
	}
	if head := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", "HEAD")); head != opts.ExpectTarget {
		t.Fatalf("local checkout advanced to %s before target proof", head)
	}
}

func TestRun_ReleaseCandidateDoesNotFastForwardIfPostPushTargetIsMissing(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	opts.ExpectTarget = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	hook := filepath.Join(fx.Origin, "hooks", "post-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ngit update-ref -d refs/heads/main\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts})
	if err == nil || report == nil || RunExitCode(report, err) != RunExitReclaimIncomplete {
		t.Fatalf("Run = %+v, %v, want partial outcome", report, err)
	}
	if report.ReleaseTargetHead != "" {
		t.Fatalf("missing target produced observed SHA %q", report.ReleaseTargetHead)
	}
	if head := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", "HEAD")); head != opts.ExpectTarget {
		t.Fatalf("local checkout advanced to %s before target proof", head)
	}
}

func TestRun_ReleaseCandidateAllowsAdvancedIntegrationBranch(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	candidate := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	target := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	runGit(t, fx.Worktree, "checkout", "-B", "develop", fx.Remote+"/develop")
	writeRepoFile(t, fx.Worktree, "later.txt", "later\n")
	runGit(t, fx.Worktree, "add", "later.txt")
	runGit(t, fx.Worktree, "commit", "-m", "advance integration")
	runGit(t, fx.Worktree, "push", fx.Remote, "develop")
	advanced := strings.TrimSpace(gitOutput(t, fx.Worktree, "rev-parse", "HEAD"))
	runGit(t, fx.Worktree, "checkout", "--detach")
	runGit(t, fx.Worktree, "branch", "-D", "develop")
	runGit(t, fx.Clone, "fetch", fx.Remote)

	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource, opts.ExpectTarget = candidate, target
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, FormatRun(report))
	}
	if report.SHA != candidate {
		t.Fatalf("promoted %s, want candidate %s", report.SHA, candidate)
	}
	if report.ReleaseTargetHead != candidate {
		t.Fatalf("observed push endpoint target = %q, want %s", report.ReleaseTargetHead, candidate)
	}
	// A push to the explicit endpoint need not refresh the clone's tracking refs.
	if got := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/develop"); got != advanced {
		t.Fatalf("remote integration ref = %s, want %s", got, advanced)
	}
	if got := gitOutput(t, fx.Origin, "rev-parse", "refs/heads/main"); got != candidate {
		t.Fatalf("remote target ref = %s, want %s", got, candidate)
	}
	if got := gitOutput(t, fx.Clone, "rev-parse", "refs/heads/main"); got != candidate {
		t.Fatalf("local target ref = %s, want %s", got, candidate)
	}
	if !strings.Contains(report.Reclaim.Skipped, "integration/default") {
		t.Fatalf("release reclaimed integration ref: %+v", report.Reclaim)
	}
}

func TestCheck_ReleaseCandidateRejectsMissingPinsAndUnrelatedCandidate(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	if _, err := Check(context.Background(), gitcmd.NewExecutor(), opts); err == nil {
		t.Fatal("missing target pin accepted")
	}
	opts.ExpectTarget = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	opts.ExpectSource = strings.Repeat("a", 40)
	if _, err := Check(context.Background(), gitcmd.NewExecutor(), opts); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("missing candidate: %v, want source mismatch", err)
	}
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	opts.NoFetch = false
	if _, err := Check(context.Background(), gitcmd.NewExecutor(), opts); err == nil {
		t.Fatal("release candidate accepted without --no-fetch")
	}
}

func TestRun_ReleaseCandidateRefusesRewrittenRemoteSource(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	opts.ExpectTarget = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	check, err := Check(context.Background(), gitcmd.NewExecutor(), opts)
	if err != nil || !check.Ready {
		t.Fatalf("Check: %v", err)
	}
	runGit(t, fx.Worktree, "push", "--force", fx.Remote, opts.ExpectTarget+":refs/heads/develop")
	_, err = runChecked(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts}, check)
	if !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("rewritten remote source: %v, want source mismatch", err)
	}
	remote := strings.TrimSpace(gitOutput(t, fx.Clone, "ls-remote", fx.Remote, "refs/heads/main"))
	if !strings.HasPrefix(remote, opts.ExpectTarget+"\t") {
		t.Fatalf("target moved after source rewrite: %s", remote)
	}
}

func TestRun_ReleaseCandidateRejectsTargetMovement(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	opts.ExpectTarget = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	check, err := Check(context.Background(), gitcmd.NewExecutor(), opts)
	if err != nil || !check.Ready {
		t.Fatalf("Check: %v", err)
	}
	runGit(t, fx.Worktree, "push", fx.Remote, opts.ExpectSource+":refs/heads/main")
	_, err = runChecked(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts}, check)
	if !errors.Is(err, ErrTargetMismatch) {
		t.Fatalf("moved target: %v, want target mismatch", err)
	}
}

func TestCheck_ReleaseCandidateIgnoresReplaceRefs(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ReleaseCandidate, opts.NoFetch = true, true
	opts.ExpectTarget = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	tip := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	tree := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", "HEAD^{tree}"))
	unrelated := strings.TrimSpace(gitOutput(t, fx.Clone, "commit-tree", tree, "-m", "unrelated candidate"))
	runGit(t, fx.Clone, "replace", tip, unrelated)
	opts.ExpectSource = unrelated
	if _, err := Check(context.Background(), gitcmd.NewExecutor(), opts); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("replacement made unrelated candidate eligible: %v", err)
	}
}

func TestCheck_ReleaseFromRemoteRefIgnoresHeadAndUpstream(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	report, err := Check(context.Background(), gitcmd.NewExecutor(), releaseRemoteOptions(fx))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !report.Ready {
		t.Fatalf("want READY, got\n%s", FormatCheck(report))
	}
	want := map[string]string{"working-tree": checkPass, "push": checkPass, "readiness contract": checkPass}
	for _, item := range report.Items {
		if status, ok := want[item.Name]; ok {
			if item.Status != status {
				t.Fatalf("%s = %+v, want %s", item.Name, item, status)
			}
			delete(want, item.Name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing rows %v:\n%s", want, FormatCheck(report))
	}
}

func TestCheck_ReleaseFromRemoteRefStillRequiresCleanCheckout(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	writeRepoFile(t, fx.Clone, "README.md", "dirty\n")
	report, err := Check(context.Background(), gitcmd.NewExecutor(), releaseRemoteOptions(fx))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	for _, item := range report.Items {
		if item.Name == "working-tree" {
			if item.Status != checkFail || !strings.Contains(item.Detail, "uncommitted") {
				t.Fatalf("working-tree = %+v", item)
			}
			return
		}
	}
	t.Fatalf("missing working-tree row:\n%s", FormatCheck(report))
}

func TestCheck_ReleaseFromLocalBranchStillRequiresHead(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	runGit(t, fx.Clone, "branch", "develop", fx.Remote+"/develop")
	opts := releaseRemoteOptions(fx)
	opts.Branch = "develop"
	report, err := Check(context.Background(), gitcmd.NewExecutor(), opts)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if report.Ready {
		t.Fatalf("local release source off HEAD must not be READY:\n%s", FormatCheck(report))
	}
	// The relaxation is for the remote ref only: a local source still fails
	// the HEAD row, not merely some other row.
	for _, item := range report.Items {
		if item.Name == "working-tree" {
			if item.Status != checkFail {
				t.Fatalf("working-tree = %+v, want FAIL for a local source off HEAD", item)
			}
			return
		}
	}
	t.Fatalf("missing working-tree row:\n%s", FormatCheck(report))
}

func TestRun_ReleaseFromRemoteRefFastForwardsDefaultAndKeepsIntegration(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: releaseRemoteOptions(fx)})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, FormatRun(report))
	}
	develop := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	if report.SHA != develop {
		t.Fatalf("integrated %s, want %s", report.SHA, develop)
	}
	runGit(t, fx.Clone, "fetch", fx.Remote)
	if got := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main")); got != develop {
		t.Fatalf("remote main = %s, want %s", got, develop)
	}
	if got := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", "HEAD")); got != develop {
		t.Fatalf("default checkout HEAD = %s, want fast-forward to %s", got, develop)
	}
	if !strings.Contains(report.Reclaim.Skipped, "integration/default") {
		t.Fatalf("release must not reclaim the integration ref: %+v", report.Reclaim)
	}
}

func TestCheck_ExpectSourceMismatchStopsBeforeMeasurement(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	report, err := Check(context.Background(), gitcmd.NewExecutor(), opts)
	if !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err = %v, want ErrSourceMismatch (report %+v)", err, report)
	}
}

func TestRun_ExpectSourceMismatchPushesNothing(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	before := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main"))
	opts := releaseRemoteOptions(fx)
	opts.ExpectSource = before
	_, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts})
	if !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err = %v, want ErrSourceMismatch", err)
	}
	runGit(t, fx.Clone, "fetch", fx.Remote)
	if got := strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/main")); got != before {
		t.Fatalf("remote main moved to %s on a mismatch", got)
	}
}

// The comparison happens after the fetch: a stale local tracking ref that
// the fetch advances to the expected commit passes, and readiness measures
// that same commit.
func TestCheck_ExpectSourceComparesTheFetchedCommit(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	runGit(t, fx.Worktree, "checkout", "-B", "develop", fx.Remote+"/develop")
	writeRepoFile(t, fx.Worktree, "later.txt", "later\n")
	runGit(t, fx.Worktree, "add", "later.txt")
	runGit(t, fx.Worktree, "commit", "-m", "later develop work")
	runGit(t, fx.Worktree, "push", fx.Remote, "develop")
	advanced := strings.TrimSpace(gitOutput(t, fx.Worktree, "rev-parse", "HEAD"))
	runGit(t, fx.Worktree, "checkout", "--detach")
	runGit(t, fx.Worktree, "branch", "-D", "develop")

	opts := releaseRemoteOptions(fx)
	opts.ExpectSource = strings.ToUpper(advanced)
	report, err := Check(context.Background(), gitcmd.NewExecutor(), opts)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if report.Plan.BranchSHA != advanced {
		t.Fatalf("measured %s, want the fetched %s", report.Plan.BranchSHA, advanced)
	}
	if !report.Ready {
		t.Fatalf("want READY, got\n%s", FormatCheck(report))
	}
}

func TestRun_ExpectSourceMatchIntegrates(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, FormatRun(report))
	}
	if !report.Integrated || report.SHA != opts.ExpectSource {
		t.Fatalf("report = %+v, want integrated %s", report, opts.ExpectSource)
	}
}

func TestNormalizeExpectSource(t *testing.T) {
	t.Parallel()
	sha1 := strings.Repeat("a", 40)
	for raw, want := range map[string]string{
		sha1:                    sha1,
		strings.ToUpper(sha1):   sha1,
		strings.Repeat("0", 64): strings.Repeat("0", 64),
		"abc1234":               "",
		strings.Repeat("g", 40): "",
		strings.Repeat("a", 41): "",
		"":                      "",
	} {
		got, err := NormalizeExpectSource(raw)
		if want == "" {
			if !errors.Is(err, ErrInvalidExpectSource) {
				t.Errorf("NormalizeExpectSource(%q) err = %v, want ErrInvalidExpectSource", raw, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("NormalizeExpectSource(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestCheck_ReleaseRejectsLocalBranchShadowingRemoteRef(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	runGit(t, fx.Clone, "branch", fx.Remote+"/develop", "HEAD")
	_, err := Check(context.Background(), gitcmd.NewExecutor(), releaseRemoteOptions(fx))
	if err == nil || !strings.Contains(err.Error(), "shadows") {
		t.Fatalf("err = %v, want the shadowing refusal", err)
	}
}

// A fetch that moves the source while run's readiness is measuring is still
// reported as a source mismatch, not as a generic revalidation error.
func TestRun_ExpectSourceMovedDuringReadinessIsAMismatch(t *testing.T) {
	t.Parallel()
	fx := releaseRemoteFixture(t)
	opts := releaseRemoteOptions(fx)
	opts.ExpectSource = strings.TrimSpace(gitOutput(t, fx.Clone, "rev-parse", fx.Remote+"/develop"))
	check, err := Check(context.Background(), gitcmd.NewExecutor(), opts)
	if err != nil || !check.Ready {
		t.Fatalf("Check: %v", err)
	}
	runGit(t, fx.Clone, "update-ref", "refs/remotes/"+fx.Remote+"/develop", fx.Remote+"/main")
	_, err = runChecked(context.Background(), gitcmd.NewExecutor(), RunOptions{CheckOptions: opts}, check)
	if !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err = %v, want ErrSourceMismatch", err)
	}
}
