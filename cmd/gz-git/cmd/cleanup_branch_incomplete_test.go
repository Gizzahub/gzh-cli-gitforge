// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// incompleteCleanupParent holds one repository, "partial", whose merged listing
// fails because it has no base branch, and whose gone listing finds feat/gone.
func incompleteCleanupParent(t *testing.T) string {
	t.Helper()
	parent := t.TempDir()
	repo := filepath.Join(parent, "partial")
	runGit(t, parent, "init", "-b", "trunk", repo)
	runGit(t, repo, "config", "user.name", "Test")
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "commit", "--allow-empty", "-m", "one")
	runGit(t, repo, "branch", "feat/gone")
	runGit(t, repo, "remote", "add", "origin", filepath.Join(parent, "missing.git"))
	runGit(t, repo, "config", "branch.feat/gone.remote", "origin")
	runGit(t, repo, "config", "branch.feat/gone.merge", "refs/heads/feat/gone")

	prevM, prevS, prevG := cleanupBranchMerged, cleanupBranchStale, cleanupBranchGone
	prevDry, prevForce, prevYes := cleanupBranchDryRun, cleanupBranchForce, cleanupBranchYes
	prevBase, prevBulk, prevQuiet := cleanupBranchBaseBranch, cleanupBranchBulkFlags, quiet
	t.Cleanup(func() {
		cleanupBranchMerged, cleanupBranchStale, cleanupBranchGone = prevM, prevS, prevG
		cleanupBranchDryRun, cleanupBranchForce, cleanupBranchYes = prevDry, prevForce, prevYes
		cleanupBranchBaseBranch, cleanupBranchBulkFlags, quiet = prevBase, prevBulk, prevQuiet
	})
	cleanupBranchMerged, cleanupBranchStale, cleanupBranchGone = true, false, false
	cleanupBranchDryRun, cleanupBranchForce, cleanupBranchYes = false, true, true
	cleanupBranchBaseBranch, quiet = "", false
	cleanupBranchBulkFlags = BulkCommandFlags{Depth: 1, Parallel: 1, Format: "default"}

	return parent
}

// Whatever the run deletes has to be named before the operator confirms, also
// when another listing of that repository failed.
func TestCleanupConfirmationNamesBranchesOfIncompleteRepository(t *testing.T) {
	parent := incompleteCleanupParent(t)
	cleanupBranchGone = true

	var err error
	out, errOut := captureOutErr(t, func() { err = runBulkCleanupBranch(t.Context(), parent, nil) })

	if err == nil {
		t.Error("error = nil, want the failed listing in the exit status")
	}
	if !strings.Contains(out, "About to delete 1 branch(es)") || !strings.Contains(out, "partial: feat/gone") {
		t.Errorf("confirmation does not name feat/gone\n%s", out)
	}
	if !strings.Contains(out, "Deleted: 1 branch(es)") {
		t.Errorf("feat/gone was not deleted\n%s", out)
	}
	if !strings.Contains(errOut, "merged branches") {
		t.Errorf("confirmation does not mention the failed listing\n%s", errOut)
	}
}

func TestCleanupWithOnlyFailedListingIsNotClean(t *testing.T) {
	parent := incompleteCleanupParent(t)

	var err error
	out, _ := captureOutErr(t, func() { err = runBulkCleanupBranch(t.Context(), parent, nil) })

	if err == nil {
		t.Error("error = nil, want the failed listing in the exit status")
	}
	if strings.Contains(out, "✓") || strings.Contains(out, "Aborted") {
		t.Errorf("a repository that could not be examined was reported as clean\n%s", out)
	}
}

func declinedTrunkParent(t *testing.T) string {
	t.Helper()
	parent := incompleteCleanupParent(t)
	repo := filepath.Join(parent, "partial")
	runGit(t, repo, "branch", "master")
	runGit(t, repo, "commit", "--allow-empty", "-m", "two")
	runGit(t, repo, "branch", "-f", "master")
	runGit(t, repo, "reset", "--hard", "HEAD~1")
	writeFile(t, repo, ".gz-git.yaml", "branch:\n  integrationBranch: trunk\n")
	prev := cleanupBranchNonCanon
	t.Cleanup(func() { cleanupBranchNonCanon = prev })
	cleanupBranchMerged, cleanupBranchNonCanon = false, true
	return parent
}

func TestCleanupSingleJSONKeepsDeclinedTrunk(t *testing.T) {
	for _, tc := range []struct {
		name        string
		merged      bool
		wantDeleted int
	}{
		{"nothing to delete", false, 0},
		{"also delete merged branch", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := declinedTrunkParent(t)
			t.Chdir(filepath.Join(parent, "partial"))
			cleanupBranchBulkFlags.Format = "json"
			cleanupBranchMerged, cleanupBranchBaseBranch = tc.merged, "trunk"
			var err error
			out, errOut := captureOutErr(t, func() { err = runCleanupBranch(cleanupBranchCmd, nil) })
			if err != nil {
				t.Fatalf("cleanup: %v\n%s", err, errOut)
			}
			var result cleanupBranchJSONOutput
			if err := json.Unmarshal([]byte(out), &result); err != nil || len(result.Repositories) != 1 {
				t.Fatalf("invalid single result: %v\n%s", err, out)
			}
			repo := result.Repositories[0]
			if result.DryRun || len(repo.Branches) != tc.wantDeleted {
				t.Fatalf("unexpected deletion result: %s", out)
			}
			r := repo.RetireRefusals
			if len(r) != 1 || r[0].Name != "master" || r[0].Location != "local" || !strings.Contains(r[0].Reason, "holds commits") {
				t.Errorf("missing declined trunk or reason: %s", out)
			}
		})
	}
}

// With nothing to delete there is no report, but a declined trunk still needs
// its reason, also with --quiet.
func TestCleanupWithOnlyDeclinedTrunkSaysWhy(t *testing.T) {
	parent := declinedTrunkParent(t)

	for _, quiet = range []bool{false, true} {
		var err error
		out, errOut := captureOutErr(t, func() { err = runBulkCleanupBranch(t.Context(), parent, nil) })
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "Aborted") || (!quiet && !strings.Contains(out, "No branches to clean up")) {
			t.Errorf("quiet %v: unexpected empty preview output %q", quiet, out)
		}
		if !strings.Contains(errOut, "master") || !strings.Contains(errOut, "holds commits") {
			t.Errorf("quiet %v: the declined trunk is not explained\n%s%s", quiet, out, errOut)
		}
	}
}
