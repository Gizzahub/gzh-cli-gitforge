// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

func TestBaseBranchMatcher(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "remote", "add", "origin", "unused")
	runGit(t, dir, "remote", "add", "team/up", "unused")
	for _, ref := range []string{
		"refs/heads/topic/a", "refs/heads/both", "refs/tags/both", "refs/tags/v1",
		"refs/remotes/origin/topic/a", "refs/remotes/team/up/topic/a",
		"refs/remotes/old/up/topic/a", // a remote that is no longer configured
		"refs/heads/origin/pruned",    // a local branch, not origin's
	} {
		runGit(t, dir, "update-ref", ref, "HEAD")
	}
	runGit(t, dir, "symbolic-ref", "refs/heads/alias", "refs/heads/topic/a")
	runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/topic/a")

	described := "v1-1-g" + gitOut(t, dir, "rev-parse", "HEAD")
	branches := []string{"main", "topic/a", "a", "both", "alias", "v1", "HEAD", "pruned", described}
	tests := []struct {
		base string
		want []string
	}{
		{"topic/a", []string{"topic/a"}},
		{"heads/topic/a", []string{"topic/a"}},
		{"refs/heads/topic/a", []string{"topic/a"}},
		// Where a remote name ends is unknown, so a goes with topic/a.
		{"origin/topic/a", []string{"topic/a", "a"}},
		{"refs/remotes/origin/topic/a", []string{"topic/a", "a"}},
		{"origin", []string{"topic/a", "a"}},
		{"team/up/topic/a", []string{"topic/a", "a"}},
		{"old/up/topic/a", []string{"topic/a", "a"}},
		{"origin/pruned", []string{"pruned"}},
		{"origin/" + described, []string{described}},
		{"alias", []string{"topic/a", "alias"}},
		{"TOPIC/A", []string{"topic/a"}},
		{"both", []string{"both"}},
		{"main", []string{"main"}},
		{"refs/tags/v1", nil},
		{"main~0", nil},
		{gitOut(t, dir, "rev-parse", "HEAD"), nil},
	}
	for _, tt := range tests {
		isBase := BaseBranchMatcher(context.Background(), gitcmd.NewExecutor(), dir, tt.base)
		var got []string
		for _, name := range branches {
			if isBase(name) {
				got = append(got, name)
			}
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("base %q matches %q, want %q", tt.base, got, tt.want)
		}
	}
}

// integFixture returns a clone on main and its remote. Both have integ, one
// commit ahead of main and holding all of the local branch topic.
func integFixture(t *testing.T) (dir, remote string) {
	t.Helper()
	remote = t.TempDir()
	runGit(t, remote, "init", "--bare")
	dir = testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "checkout", "-b", "integ")
	runGit(t, dir, "commit", "--allow-empty", "-m", "work")
	runGit(t, dir, "branch", "topic")
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "push", "-u", "origin", "main", "integ")
	return dir, remote
}

func TestBulkCleanup_KeepsItsBase(t *testing.T) {
	for _, base := range []string{"integ", "refs/heads/integ", "origin/integ", "refs/remotes/origin/integ"} {
		t.Run(base, func(t *testing.T) {
			dir, remote := integFixture(t)
			got := cleanupStale(t, BulkCleanupOptions{
				Directory: dir, IncludeGone: true, DeleteRemote: true, BaseBranch: base,
			})
			if !slices.Equal(got.DeletedBranches, []string{"topic"}) || len(got.FailedBranches) != 0 {
				t.Errorf("deleted %v, failed %+v, want only topic deleted", got.DeletedBranches, got.FailedBranches)
			}

			got = cleanupWith(t, BulkCleanupOptions{
				Directory: dir, IncludeMerged: true, DeleteRemote: true, BaseBranch: base,
			})
			if len(got.DeletedBranches) != 0 || len(got.FailedBranches) != 0 {
				t.Errorf("deleted %v, failed %+v, want nothing selected", got.DeletedBranches, got.FailedBranches)
			}
			if got.ProtectedCount != 2 {
				t.Errorf("protected = %d, want main and integ", got.ProtectedCount)
			}
			if !refExists(t, dir, "refs/heads/integ") || !refExists(t, remote, "refs/heads/integ") {
				t.Error("the base was deleted")
			}
		})
	}
}

// The prune can take away the ref that the base names, and with it leaves the
// local branch as the only one that holds the commits.
func TestBulkCleanup_KeepsBaseWhoseUpstreamIsGone(t *testing.T) {
	for _, tt := range []struct {
		base      string
		protected int
		status    string
	}{
		{"integ", 1, StatusNothingToDo},
		{"origin/integ", 0, StatusError},
		{"origin", 0, StatusError},
		{"integ@{u}", 0, StatusError},
	} {
		t.Run(tt.base, func(t *testing.T) {
			dir, remote := integFixture(t)
			runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/integ")
			runGit(t, remote, "update-ref", "-d", "refs/heads/integ")

			// The second run starts with the ref already pruned.
			for range 2 {
				got := cleanupWith(t, BulkCleanupOptions{Directory: dir, IncludeGone: true, BaseBranch: tt.base})
				if len(got.DeletedBranches) != 0 || got.ProtectedCount != tt.protected || got.Status != tt.status {
					t.Errorf("deleted %v, protected %d, status %s, want nothing deleted, %d, %s",
						got.DeletedBranches, got.ProtectedCount, got.Status, tt.protected, tt.status)
				}
				if tt.status == StatusError && !strings.Contains(got.Message, tt.base) {
					t.Errorf("message = %q, want the base named", got.Message)
				}
			}
			if !refExists(t, dir, "refs/heads/integ") {
				t.Error("the base was deleted")
			}
		})
	}
}

// A mistyped base protects nothing, so the repository must lose nothing. The
// others in the same run are cleaned up as asked.
func TestBulkCleanup_UnresolvedBaseStopsOnlyThatRepository(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"bad", "good"} {
		dir := filepath.Join(root, name)
		runGit(t, root, "init", "-b", "main", dir)
		runGit(t, dir, "config", "user.name", "Test")
		runGit(t, dir, "config", "user.email", "test@example.com")
		runGit(t, dir, "commit", "--allow-empty", "-m", "one")
		runGit(t, dir, "branch", "topic")
	}
	runGit(t, filepath.Join(root, "good"), "branch", "integ")

	result, err := NewClient().BulkCleanup(context.Background(), BulkCleanupOptions{
		Directory: root, Parallel: 1, BaseBranch: "integ",
		IncludeMerged: true, IncludeStale: true, StaleThreshold: 1, IncludeGone: true, IncludeSuperseded: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Repositories) != 2 {
		t.Fatalf("processed %d repositories, want 2", len(result.Repositories))
	}
	for _, got := range result.Repositories {
		if filepath.Base(got.Path) == "good" {
			if got.Error != nil || !slices.Equal(got.DeletedBranches, []string{"topic"}) {
				t.Errorf("good: deleted %v, error %v, want topic deleted", got.DeletedBranches, got.Error)
			}
			continue
		}
		if got.Status != StatusError || !strings.Contains(got.Message, `base "integ"`) || len(got.DeletedBranches) != 0 {
			t.Errorf("bad: status %s, message %q, deleted %v, want an error that names the base", got.Status, got.Message, got.DeletedBranches)
		}
	}
	if !refExists(t, filepath.Join(root, "bad"), "refs/heads/topic") {
		t.Error("topic was deleted without a base")
	}
}

// Non-canonical compares with the canonical branch, not with the base. It keeps
// the current branch in any case too.
func TestBulkCleanup_NonCanonicalWithUnresolvedBase(t *testing.T) {
	for _, tt := range []struct {
		head string
		want []string
	}{
		{"refs/heads/trunk", []string{"master"}},
		{"refs/heads/MASTER", []string{}},
	} {
		dir := testutil.TempGitRepoWithCommit(t)
		runGit(t, dir, "branch", "-M", "trunk")
		runGit(t, dir, "branch", "-f", "master")
		runGit(t, dir, "symbolic-ref", "HEAD", tt.head)
		got := cleanupWith(t, BulkCleanupOptions{
			Directory: dir, BaseBranch: "missing", IncludeNonCanonical: true,
			CanonicalResolver: func(context.Context, string) (string, []string, error) { return "trunk", nil, nil },
		})
		if got.Error != nil || !slices.Equal(got.DeletedBranches, tt.want) || len(got.FailedBranches) != 0 {
			t.Errorf("HEAD %s: deleted %v, failed %+v, error %v, want %v deleted", tt.head, got.DeletedBranches, got.FailedBranches, got.Error, tt.want)
		}
	}
}

// The pruned origin/integ still resolves, but to a local branch of that name.
func TestBulkCleanup_KeepsPrunedBaseThatResolvesToALocalBranch(t *testing.T) {
	dir, remote := integFixture(t)
	runGit(t, dir, "branch", "origin/integ", "main")
	runGit(t, remote, "update-ref", "-d", "refs/heads/integ")
	for range 2 {
		got := cleanupWith(t, BulkCleanupOptions{Directory: dir, IncludeGone: true, BaseBranch: "origin/integ"})
		if len(got.DeletedBranches) != 0 || got.ProtectedCount != 1 || got.Error != nil {
			t.Errorf("deleted %v, protected %d, error %v, want integ protected", got.DeletedBranches, got.ProtectedCount, got.Error)
		}
	}
}

// The remote team/up is gone from the config, and team is another remote.
func TestBulkCleanup_KeepsBaseOfRemovedRemoteInsideAnother(t *testing.T) {
	dir, _ := integFixture(t)
	runGit(t, dir, "remote", "add", "team", "unused")
	runGit(t, dir, "update-ref", "refs/remotes/team/up/integ", "integ")
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, BaseBranch: "team/up/integ"})
	if !slices.Equal(got.DeletedBranches, []string{"topic"}) || got.Error != nil {
		t.Errorf("deleted %v, error %v, want only topic deleted", got.DeletedBranches, got.Error)
	}
}

// The default branch of origin is pruned, and origin is a local branch too.
func TestBulkCleanup_KeepsPrunedDefaultBranchOfRemote(t *testing.T) {
	for _, base := range []string{"origin", "ORIGIN", "refs/remotes/origin/HEAD"} {
		dir, remote := integFixture(t)
		runGit(t, dir, "branch", "origin", "main")
		runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/integ")
		runGit(t, remote, "update-ref", "-d", "refs/heads/integ")
		for range 2 {
			got := cleanupWith(t, BulkCleanupOptions{Directory: dir, IncludeGone: true, BaseBranch: base})
			if len(got.DeletedBranches) != 0 {
				t.Errorf("base %s: deleted %v, want nothing", base, got.DeletedBranches)
			}
		}
	}
}

// linkedWorktree adds a worktree whose HEAD names the branch as given.
func linkedWorktree(t *testing.T, dir, name string) {
	t.Helper()
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, dir, "worktree", "add", "--detach", linked)
	runGit(t, linked, "symbolic-ref", "HEAD", "refs/heads/"+name)
}

func TestBulkCleanup_KeepsBranchOfLinkedWorktreeInAnyCase(t *testing.T) {
	dir, _ := integFixture(t)
	linkedWorktree(t, dir, "TOPIC")
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, BaseBranch: "main"})
	if !slices.Equal(got.DeletedBranches, []string{"integ"}) || len(got.FailedBranches) != 0 {
		t.Errorf("deleted %v, failed %+v, want only integ deleted", got.DeletedBranches, got.FailedBranches)
	}
}

// Each file is one place where git records a branch in use. The names differ in
// case, so git itself would delete the branch.
func TestInUseMatcher_ReadsWorktreeState(t *testing.T) {
	id := strings.Repeat("a", 40)
	for file, content := range map[string]string{
		"HEAD":                     "ref: refs/heads/TOPIC\n",
		"rebase-merge/head-name":   "refs/heads/TOPIC\n",
		"rebase-merge/update-refs": "refs/heads/TOPIC\n" + id + "\n" + id + "\n",
		"rebase-apply/head-name":   "refs/heads/TOPIC\n",
		"BISECT_START":             "TOPIC\n",
	} {
		for _, gitDir := range []string{".git", ".git/worktrees/linked"} {
			dir := testutil.TempGitRepoWithCommit(t)
			linked := filepath.Join(t.TempDir(), "linked")
			runGit(t, dir, "worktree", "add", "--detach", linked)
			// The list then names no branch for the main worktree.
			runGit(t, dir, "config", "core.bare", "true")
			path := filepath.Join(dir, gitDir, file)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			isInUse, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), linked)
			if err != nil {
				t.Fatalf("%s/%s: %v", gitDir, file, err)
			}
			if !isInUse("topic") || isInUse("other") {
				t.Errorf("%s/%s: topic %v, other %v, want only topic in use", gitDir, file, isInUse("topic"), isInUse("other"))
			}
		}
	}
}

// HEAD is a file, a reftable record or, with core.preferSymlinkRefs, a symbolic
// link, which dangles once the branches are packed.
func TestInUseMatcher_ReadsHeadInAnyStorage(t *testing.T) {
	for _, storage := range []string{"files", "reftable", "symlink"} {
		t.Run(storage, func(t *testing.T) {
			dir := t.TempDir()
			format := storage
			if storage == "symlink" {
				format = "files"
			}
			if err := exec.CommandContext(t.Context(), "git", "init", "--ref-format="+format, dir).Run(); err != nil {
				t.Skipf("this git cannot create the repository: %v", err)
			}
			runGit(t, dir, "config", "user.name", "Test")
			runGit(t, dir, "config", "user.email", "test@example.com")
			if storage == "symlink" {
				runGit(t, dir, "config", "core.preferSymlinkRefs", "true")
			}
			runGit(t, dir, "commit", "--allow-empty", "-m", "one")
			runGit(t, dir, "branch", "other")
			runGit(t, dir, "checkout", "-b", "topic")
			linked := filepath.Join(t.TempDir(), "linked")
			runGit(t, dir, "worktree", "add", "-b", "side", linked)
			runGit(t, dir, "pack-refs", "--all")
			runGit(t, dir, "config", "core.bare", "true")

			isInUse, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), linked)
			if err != nil {
				t.Fatal(err)
			}
			if !isInUse("TOPIC") || !isInUse("SIDE") || isInUse("other") {
				t.Errorf("topic %v, side %v, other %v, want only topic and side in use",
					isInUse("TOPIC"), isInUse("SIDE"), isInUse("other"))
			}
		})
	}
}

func TestInUseMatcher_AcceptsAnyWorktreeEntry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "R&D")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "one")
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, dir, "worktree", "add", "-b", "topic", linked)
	// As in a submodule whose main directory was removed.
	runGit(t, dir, "config", "core.worktree", "../../gone")

	// git follows a link here, and passes over what is not a worktree.
	entries, moved := filepath.Join(dir, ".git", "worktrees"), filepath.Join(dir, ".git", "moved")
	if err := errors.Join(
		os.Rename(entries, moved),
		os.MkdirAll(filepath.Join(entries, "empty"), 0o755),
		os.WriteFile(filepath.Join(entries, ".DS_Store"), nil, 0o600),
	); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(moved, "linked"), filepath.Join(entries, "linked")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	isInUse, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), linked)
	if err != nil {
		t.Fatal(err)
	}
	if !isInUse("topic") || isInUse("other") {
		t.Errorf("topic %v, other %v, want only topic in use", isInUse("topic"), isInUse("other"))
	}
}

func TestInUseMatcher_RelativeCommonDir(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "branch", "-M", "main")
	runGit(t, dir, "worktree", "add", "-b", "topic", filepath.Join(t.TempDir(), "linked"))
	runGit(t, dir, "worktree", "add", "--detach", filepath.Join(t.TempDir(), "detached"))
	executor := gitcmd.NewExecutor(gitcmd.WithEnv([]string{"GIT_COMMON_DIR=.git"}))
	inUse, err := InUseMatcher(t.Context(), executor, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !inUse("main") || !inUse("topic") || inUse("other") {
		t.Error("expected only main and topic to be protected")
	}
}

func TestInUseMatcher_EmptyGitdirStillProtectsHead(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "worktree", "add", "-b", "topic", filepath.Join(t.TempDir(), "linked"))
	if err := os.Truncate(filepath.Join(dir, ".git", "worktrees", "linked", "gitdir"), 0); err != nil {
		t.Fatal(err)
	}
	inUse, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !inUse("topic") {
		t.Error("empty gitdir hid a linked HEAD")
	}
}

func TestInUseMatcher_BareHead(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "--bare")
	runGit(t, dir, "symbolic-ref", "HEAD", "refs/heads/topic")
	inUse, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !inUse("topic") || inUse("other") {
		t.Error("expected only the bare repository's HEAD to be protected")
	}
}

func TestInUseMatcher_CorruptLinkedHead(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "worktree", "add", "-b", "topic", filepath.Join(t.TempDir(), "linked"))
	head := filepath.Join(dir, ".git", "worktrees", "linked", "HEAD")
	for _, data := range []string{"", "not an object id\n", "ref: refs/heads/\n"} {
		if err := os.WriteFile(head, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), dir)
		if err == nil || !strings.Contains(err.Error(), filepath.Join("worktrees", "linked")) {
			t.Errorf("HEAD %q: expected an error naming the worktree, got %v", data, err)
		}
	}
}

func TestInUseMatcher_FailsOnUnreadableHead(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, dir, "worktree", "add", "--detach", linked)
	if err := os.Remove(filepath.Join(dir, ".git", "worktrees", "linked", "HEAD")); err != nil {
		t.Fatal(err)
	}
	_, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), dir)
	if err == nil || !strings.Contains(err.Error(), filepath.Join("worktrees", "linked")) {
		t.Errorf("error = %v, want one that names the worktree with the unknown branch", err)
	}
}

// git answers for a reftable without records as it does for a detached HEAD.
func TestInUseMatcher_FailsOnEmptyReftable(t *testing.T) {
	for _, ref := range []string{"", "refs/tags/HEAD", "refs/heads/HEAD"} {
		t.Run("empty/"+ref, func(t *testing.T) {
			checkBrokenReftable(t, ref, false)
		})
	}
	t.Run("missing tables.list", func(t *testing.T) {
		checkBrokenReftable(t, "", true)
	})
}

func checkBrokenReftable(t *testing.T, ref string, missing bool) {
	t.Helper()
	dir := t.TempDir()
	if err := exec.CommandContext(t.Context(), "git", "init", "--ref-format=reftable", dir).Run(); err != nil {
		t.Skipf("this git cannot create the repository: %v", err)
	}
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "one")
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, dir, "worktree", "add", "-b", "topic", linked)
	if ref != "" {
		runGit(t, dir, "update-ref", ref, "HEAD")
	}
	tables := filepath.Join(dir, ".git", "worktrees", "linked", "reftable", "tables.list")
	if missing {
		if err := os.Remove(tables); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Truncate(tables, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), dir); err == nil {
		t.Error("no error, want one: the branch of the worktree is unknown")
	}
}

func TestNameMatcher(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"topic", "TOPIC", true},
		{"stra\u00dfe", "STRASSE", true},
		{"caf\u00e9", "cafe\u0301", true},
		{"CAF\u00c9", "cafe\u0301", true},
		{"\u13e5", "\uabb5", true},
		{"cafe", "caf\u00e9", false},
		{"topic", "topic2", false},
	} {
		if nameMatcher([]string{tt.a})(tt.b) != tt.want || nameMatcher([]string{tt.b})(tt.a) != tt.want {
			t.Errorf("%q and %q: want match %v", tt.a, tt.b, tt.want)
		}
	}
	if nameMatcher(nil)("topic") {
		t.Error("no names match topic")
	}
}

func TestInUseMatcher_FailsOnUnreadableState(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	if err := os.Mkdir(filepath.Join(dir, ".git", "BISECT_START"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := InUseMatcher(t.Context(), gitcmd.NewExecutor(), dir); err == nil {
		t.Error("no error, want one: the branch in use is unknown")
	}
}

func TestBulkCleanup_NonCanonicalKeepsTrunkOfLinkedWorktree(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "branch", "-M", "trunk")
	runGit(t, dir, "branch", "-f", "master")
	linkedWorktree(t, dir, "MASTER")
	got := cleanupWith(t, BulkCleanupOptions{
		Directory: dir, IncludeNonCanonical: true,
		CanonicalResolver: func(context.Context, string) (string, []string, error) { return "trunk", nil, nil },
	})
	if len(got.DeletedBranches) != 0 || len(got.FailedBranches) != 0 {
		t.Errorf("deleted %v, failed %+v, want nothing", got.DeletedBranches, got.FailedBranches)
	}
	if len(got.RetireRefusals) != 1 || got.RetireRefusals[0].Reason != InUseReason {
		t.Errorf("refusals = %+v, want master refused for its worktree", got.RetireRefusals)
	}

	runGit(t, dir, "checkout", "--detach")
	runGit(t, dir, "commit", "--allow-empty", "-m", "only on master")
	runGit(t, dir, "update-ref", "refs/heads/master", "HEAD")
	runGit(t, dir, "checkout", "trunk")
	got = cleanupWith(t, BulkCleanupOptions{
		Directory: dir, IncludeNonCanonical: true,
		CanonicalResolver: func(context.Context, string) (string, []string, error) { return "trunk", nil, nil },
	})
	if len(got.RetireRefusals) != 1 || !strings.Contains(got.RetireRefusals[0].Reason, InUseReason+"; also holds commits") {
		t.Errorf("refusals = %+v, want master refused for its worktree and its commit", got.RetireRefusals)
	}
}

func TestBulkCleanup_NonCanonicalSaysWhenUseIsUnknown(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "branch", "-M", "trunk")
	runGit(t, dir, "branch", "master")
	if err := os.Mkdir(filepath.Join(dir, ".git", "BISECT_START"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := cleanupWith(t, BulkCleanupOptions{
		Directory: dir, IncludeNonCanonical: true,
		CanonicalResolver: func(context.Context, string) (string, []string, error) { return "trunk", nil, nil },
	})
	if len(got.DeletedBranches) != 0 || got.Error == nil {
		t.Errorf("deleted %v, error %v, want nothing deleted and an error", got.DeletedBranches, got.Error)
	}
	if len(got.RetireRefusals) != 1 || got.RetireRefusals[0].Reason != inUseUnknownReason {
		t.Errorf("refusals = %+v, want master refused as its use is unknown", got.RetireRefusals)
	}
}

// A declaration of Main means main where the filesystem ignores case.
func TestBulkCleanup_NonCanonicalKeepsCanonicalInAnyCase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "branch", "-M", "main")
	runGit(t, dir, "update-ref", "refs/remotes/origin/Main", "HEAD")
	runGit(t, dir, "checkout", "-b", "work")
	got := cleanupWith(t, BulkCleanupOptions{
		Directory: dir, IncludeNonCanonical: true,
		CanonicalResolver: func(context.Context, string) (string, []string, error) { return "Main", nil, nil },
	})
	if got.NonCanonicalCount != 0 || !refExists(t, dir, "refs/heads/main") {
		t.Errorf("selected %d, deleted %v, want main kept", got.NonCanonicalCount, got.DeletedBranches)
	}
}

func TestBulkCleanup_KeepsBaseOfRemovedRemote(t *testing.T) {
	dir, _ := integFixture(t)
	runGit(t, dir, "update-ref", "refs/remotes/old/integ", "integ")
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, BaseBranch: "old/integ"})
	if !slices.Equal(got.DeletedBranches, []string{"topic"}) || got.Error != nil {
		t.Errorf("deleted %v, error %v, want only topic deleted", got.DeletedBranches, got.Error)
	}
}

// What git checkout TOPIC leaves behind on a filesystem that ignores case. On
// one that does not, HEAD is unborn here and topic is kept all the same.
func TestBulkCleanup_KeepsCurrentBranchInAnyCase(t *testing.T) {
	dir, _ := integFixture(t)
	runGit(t, dir, "symbolic-ref", "HEAD", "refs/heads/TOPIC")
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, BaseBranch: "main"})
	if !slices.Equal(got.DeletedBranches, []string{"integ"}) || len(got.FailedBranches) != 0 {
		t.Errorf("deleted %v, failed %+v, want only integ deleted", got.DeletedBranches, got.FailedBranches)
	}
}

// A tag of the same name must not hide the base, or main, from the name checks.
func TestBulkCleanup_KeepsStaleBaseWithTagOfSameName(t *testing.T) {
	dir, _ := integFixture(t)
	runGit(t, dir, "tag", "integ")
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, BaseBranch: "integ"})
	if !slices.Equal(got.DeletedBranches, []string{"topic"}) || len(got.FailedBranches) != 0 {
		t.Errorf("deleted %v, failed %+v, want only topic deleted", got.DeletedBranches, got.FailedBranches)
	}
}

func TestBulkCleanup_KeepsBuiltInNamesInAnyCase(t *testing.T) {
	dir := testutil.TempGitRepoWithCommit(t)
	runGit(t, dir, "checkout", "-B", "main")
	for _, name := range []string{"Develop", "Release/1", "Staging"} {
		runGit(t, dir, "branch", name)
	}
	// Patterns from the caller stay exact.
	got := cleanupStale(t, BulkCleanupOptions{Directory: dir, ProtectPatterns: []string{"staging"}})
	if !slices.Equal(got.DeletedBranches, []string{"Staging"}) {
		t.Errorf("deleted %v, want only Staging", got.DeletedBranches)
	}
}
