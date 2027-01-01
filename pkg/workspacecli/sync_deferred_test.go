// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// originWithConfig returns a remote whose repository holds the given config.
func originWithConfig(t *testing.T, body string) string {
	t.Helper()
	fx := testutil.TempWorktreeWithBareOrigin(t)
	if body != "" {
		writeStrategyConfig(t, filepath.Join(fx.Clone, DefaultConfigFile), body)
		runGit(t, fx.Clone, "add", DefaultConfigFile)
		runGit(t, fx.Clone, "commit", "-m", "config")
		runGit(t, fx.Clone, "push", "origin", "HEAD")
	}
	return fx.Origin
}

// What one config calls an orphan may be a repository of any other config of
// the run, so a recursive sync deletes only once it knows all of them.
func TestRecursiveSyncDeletesOrphansLast(t *testing.T) {
	repo := testutil.TempWorktreeWithBareOrigin(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "missing") {
			http.NotFound(w, r)
			return
		}
		name := "app"
		if strings.Contains(r.URL.Path, "second") {
			name = "old"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `[{"id":1,"name":%[2]q,"path":%[2]q,"path_with_namespace":"g/%[2]s","default_branch":"master","http_url_to_repo":%[1]q,"ssh_url_to_repo":%[1]q}]`, repo.Origin, name)
	}))
	defer server.Close()

	entry := func(path, org string) string {
		return fmt.Sprintf("  forge:\n    path: %s\n    source:\n      provider: gitlab\n      org: %s\n      baseURL: %s\n"+
			"    sync:\n      strategy: pull\n      cleanupOrphans: true\n", path, org, server.URL)
	}
	forge := func(path, org string) string { return "workspaces:\n" + entry(path, org) }
	list := func(path string) string {
		return fmt.Sprintf("strategy: pull\nrepositories:\n  - name: old\n    url: %q\n    path: %s\n", repo.Origin, path)
	}

	for _, tc := range []struct {
		name, root, a, b string
		orphan           string
		args             []string
		strategy         string // of a and b, "pull" when empty
		staleB           string // a file that b, one commit behind, holds untracked
		localB           string // the config that b commits on a branch of its own
		kept             bool
		output           string
	}{
		{name: "orphan of a child", a: forge("../shared", "first")},
		{name: "orphan of the root", root: entry("org", "first"), orphan: "org/old"},
		{name: "later sibling lists it", a: forge("../shared", "first"), b: list("../shared/old"), kept: true},
		{name: "earlier sibling lists it", a: list("../shared/old"), b: forge("../shared", "first"), kept: true},
		{name: "siblings share the directory", a: forge("../shared", "first"), b: forge("../shared", "second"), kept: true},
		{name: "sibling cannot list its repositories", a: forge("../shared", "first"), b: forge("../shared", "missing"), kept: true, output: "Not every repository is known"},
		{name: "child lists an orphan of the root", root: entry("org", "first"), orphan: "org/old", b: list("../org/old"), kept: true},
		{
			name: "sibling too dirty to update", a: forge("../shared", "first"), b: list("../shared/old"),
			staleB: "draft.txt", kept: true, output: "was not brought up to date",
		},
		{
			name: "sibling only fetched", a: forge("../shared", "first"), b: list("../shared/old"),
			strategy: "fetch", staleB: ".git/marker", kept: true, output: "was not brought up to date",
		},
		{
			name: "sibling left alone by skip", a: forge("../shared", "first"), b: list("../shared/old"),
			strategy: "skip", staleB: ".git/marker", kept: true, output: "was left as it is by the skip strategy",
		},
		{
			name: "sibling whose rebase was aborted", a: forge("../shared", "first"), b: list("../shared/old"),
			strategy: "rebase", staleB: ".git/marker", localB: list("../elsewhere"), kept: true, output: "was not brought up to date",
		},
		{
			name: "config below the depth limit", a: forge("../shared", "first"),
			b:    fmt.Sprintf("workspaces:\n  c:\n    path: c\n    url: %q\n", originWithConfig(t, list("../../elsewhere"))),
			args: []string{"--recursive-depth", "1"}, kept: true, output: "was not synced",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.orphan == "" {
				tc.orphan = "shared/old"
			}
			orphan := filepath.Join(root, filepath.FromSlash(tc.orphan))
			runGit(t, root, "clone", repo.Origin, orphan)
			// Out of the working tree, as a dirty repository alone keeps orphans.
			marker := filepath.Join(orphan, ".git", "marker")
			writeStrategyConfig(t, marker, "orphan\n")
			originB := originWithConfig(t, tc.b)
			if tc.staleB != "" {
				runGit(t, root, "clone", originB, "b")
				runGit(t, filepath.Join(root, "b"), "reset", "--hard", "HEAD~1")
				writeStrategyConfig(t, filepath.Join(root, "b", filepath.FromSlash(tc.staleB)), "local\n")
			}
			if tc.localB != "" {
				b := filepath.Join(root, "b")
				runGit(t, b, "checkout", "--no-track", "-b", "feature")
				writeStrategyConfig(t, filepath.Join(b, DefaultConfigFile), tc.localB)
				runGit(t, b, "add", DefaultConfigFile)
				runGit(t, b, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-m", "local config")
			}
			if tc.strategy == "" {
				tc.strategy = "pull"
			}
			path := filepath.Join(root, DefaultConfigFile)
			writeStrategyConfig(t, path, fmt.Sprintf("strategy: %s\nworkspaces:\n  a:\n    path: a\n    url: %q\n  b:\n    path: b\n    url: %q\n",
				tc.strategy, originWithConfig(t, tc.a), originB)+tc.root)
			t.Chdir(root)

			cmd := CommandFactory{}.newSyncCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"--config", path, "--recurse-workspaces"}, tc.args...))
			err := cmd.Execute()
			if _, statErr := os.Stat(marker); (statErr == nil) != tc.kept {
				t.Fatalf("orphan kept = %v, want %v (sync error %v)\n%s", statErr == nil, tc.kept, err, out.String())
			}
			if !strings.Contains(out.String(), tc.output) {
				t.Errorf("output does not say %q:\n%s", tc.output, out.String())
			}
			if tc.output == "" && strings.Contains(out.String(), "Not every repository is known") {
				t.Errorf("the run should know every repository:\n%s", out.String())
			}
		})
	}
}

// The root syncs b as writable before it knows what a declares.
func TestRecursiveSyncRecordsAccessDeclaredLater(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, DefaultConfigFile)
	a := originWithConfig(t, "workspaces:\n  vendor:\n    path: ../b\n    access: read-only\n")
	writeStrategyConfig(t, path, fmt.Sprintf("strategy: pull\nworkspaces:\n  a:\n    path: a\n    url: %q\n  b:\n    path: b\n    url: %q\n", a, originWithConfig(t, "")))
	t.Chdir(root)

	cmd := CommandFactory{}.newSyncCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--config", path, "--recurse-workspaces"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("sync: %v\n%s", err, out.String())
	}
	for name, want := range map[string]bool{"a": false, "b": true} {
		access, _, err := config.WorkspacePushAccess(filepath.Join(root, name))
		if err != nil || access.IsReadOnly() != want {
			t.Errorf("push access of %s = %q, %v, want read-only %v\n%s", name, access, err, want, out.String())
		}
	}
}

func TestDeferredSyncHold(t *testing.T) {
	action := func(name string, kind reposync.ActionType, readOnly bool) reposync.Action {
		return reposync.Action{Repo: reposync.RepoSpec{Name: name, TargetPath: name}, Type: kind, ReadOnly: readOnly}
	}
	raw := []reposync.Action{
		action("app", reposync.ActionUpdate, false),
		action("old", reposync.ActionDelete, true),
		action("old", reposync.ActionDelete, false),
		action("vetoed", reposync.ActionDelete, false),
	}
	settled := []reposync.Action{raw[0], raw[2]}
	base := t.TempDir()

	d := newDeferredSync()
	if run := d.hold(settled, raw, base, false); len(run) != 1 || run[0].Repo.Name != "app" {
		t.Errorf("actions to run = %+v, want only app", run)
	}
	if len(d.planned) != 3 || !d.planned[1].ReadOnly || d.planned[2].ReadOnly {
		t.Errorf("planned = %+v, want app and both deletions of old", d.planned)
	}
	for _, planned := range d.planned {
		if !filepath.IsAbs(planned.Repo.TargetPath) {
			t.Errorf("planned path %q is not absolute", planned.Repo.TargetPath)
		}
	}

	dry := newDeferredSync()
	if run := dry.hold(settled, raw, base, true); len(run) != 2 || len(dry.planned) != 1 {
		t.Errorf("dry run runs %+v and plans %+v, want the deletion to stay with the run", run, dry.planned)
	}
}

// A deletion is no repository that a push could follow.
func TestCollectPushTargetsSkipsDeletions(t *testing.T) {
	result := reposync.ExecutionResult{Succeeded: []reposync.ActionResult{
		{Action: reposync.Action{Repo: reposync.RepoSpec{Name: "old", TargetPath: filepath.Join(t.TempDir(), "old")}, Type: reposync.ActionDelete}},
	}}
	if targets := collectPushTargets(result, "", nil); len(targets) != 0 {
		t.Errorf("push targets = %+v, want none", targets)
	}
}

// An update that was skipped, or that only fetched, succeeds all the same.
func TestFindUnreadNotesOutdatedRepositories(t *testing.T) {
	updated := &reposync.PostSyncStatus{}
	for _, tc := range []struct {
		name     string
		strategy reposync.Strategy
		status   *reposync.PostSyncStatus
		noResult bool
		want     bool // the run knows every repository
	}{
		{name: "updated", strategy: reposync.StrategyPull, status: updated, want: true},
		{name: "ahead", strategy: reposync.StrategyPull, status: &reposync.PostSyncStatus{AheadBy: 1}, want: true},
		{name: "reset and dirty", strategy: reposync.StrategyReset, status: &reposync.PostSyncStatus{IsDirty: true}, want: true},
		{name: "skipped or dry run", strategy: reposync.StrategyPull},
		{name: "behind", strategy: reposync.StrategyFetch, status: &reposync.PostSyncStatus{BehindBy: 1}},
		{name: "fetched, remote unreadable", strategy: reposync.StrategyFetch, status: updated},
		{name: "status unreadable", strategy: reposync.StrategyReset, status: &reposync.PostSyncStatus{StatusErr: errors.New("git status failed")}},
		{name: "conflicts", strategy: reposync.StrategyRebase, status: &reposync.PostSyncStatus{HasConflicts: true}},
		{name: "pull refused a dirty tree", strategy: reposync.StrategyPull, status: &reposync.PostSyncStatus{IsDirty: true}},
		{name: "no result", noResult: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action := reposync.Action{
				Repo: reposync.RepoSpec{Name: "app", TargetPath: t.TempDir()}, Type: reposync.ActionUpdate, Strategy: tc.strategy,
			}
			d := newDeferredSync()
			d.planned = []reposync.Action{action}
			if !tc.noResult {
				d.synced.Succeeded = []reposync.ActionResult{{Action: action, PostStatus: tc.status}}
			}
			d.findUnread(t.Context(), nil)
			if got := len(d.unread) == 0; got != tc.want {
				t.Errorf("knows every repository = %v, want %v: %v", got, tc.want, d.unread)
			}
		})
	}
}

// The upstream of a branch need not be the branch that the repository syncs to.
func TestContainsRemoteTarget(t *testing.T) {
	origin := originWithConfig(t, "strategy: pull\n")
	root := t.TempDir()
	path := filepath.Join(root, "app")
	runGit(t, root, "clone", origin, "app")
	runGit(t, path, "checkout", "-b", "feature", "HEAD~1")
	runGit(t, path, "push", "-u", "origin", "feature")
	for _, tc := range []struct {
		branch, current string
		want            bool
	}{
		{branch: "", current: "feature"},
		{branch: "feature", current: "feature", want: true},
		{branch: "gone, feature", current: "feature", want: true},
		{branch: "HEAD,feature", current: "feature"},
		{branch: "gone", current: "feature"},
		{branch: "local", current: "local"},
	} {
		repo := reposync.RepoSpec{TargetPath: path, Branch: tc.branch}
		if got := containsRemoteTarget(t.Context(), repo, tc.current); got != tc.want {
			t.Errorf("branch %q on %s: contains the target = %v, want %v", tc.branch, tc.current, got, tc.want)
		}
	}
	runGit(t, path, "merge", "--ff-only", "origin/HEAD")
	if !containsRemoteTarget(t.Context(), reposync.RepoSpec{TargetPath: path}, "feature") {
		t.Error("a branch that merged origin/HEAD should contain it")
	}
}
