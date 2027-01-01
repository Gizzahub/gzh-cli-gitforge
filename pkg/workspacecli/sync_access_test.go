// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"context"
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

// A read-only entry that plans no action of its own still protects every
// repository below it, as it does for push.
func TestWorkspaceSyncReadOnlyCoversRepositoriesBelow(t *testing.T) {
	for _, tc := range []struct{ name, workspaces string }{
		{"entry without url", "workspaces:\n  vendor:\n    path: %[1]q\n    access: read-only\n"},
		{"config entry that is not synced", "workspaces:\n  vendor:\n    type: config\n    path: %[1]q\n    access: read-only\n"},
		{"writable entry below", "workspaces:\n  vendor:\n    path: %[1]q\n    access: read-only\n" +
			"  app:\n    type: git\n    path: %[2]q\n    url: %[3]q\n    access: read-write\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := localWorkFixture(t)
			dir := t.TempDir()
			path := filepath.Join(dir, DefaultConfigFile)
			workspaces := fmt.Sprintf(tc.workspaces, filepath.Dir(work.clone), work.clone, work.origin)
			writeStrategyConfig(t, path, work.repositories("reset")+workspaces)
			t.Chdir(dir)

			cmd := CommandFactory{}.newSyncCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"--config", path})
			// pull skips or fails on the edited tree; only the kept work matters.
			err := cmd.Execute()
			if !work.kept(t) {
				t.Fatalf("reset a repository below a read-only entry (sync error %v)\n%s", err, out.String())
			}
			access, _, accessErr := config.WorkspacePushAccess(work.clone)
			if accessErr != nil || !access.IsReadOnly() {
				t.Fatalf("push access = %q, %v, want read-only\n%s", access, accessErr, out.String())
			}
		})
	}
}

// One broken child keeps the whole tree from loading; what it declares is
// unknown, so the sync must not discard work and must say so.
func TestWorkspaceSyncBrokenChildKeepsLocalWork(t *testing.T) {
	work := localWorkFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, DefaultConfigFile)
	writeStrategyConfig(t, filepath.Join(dir, "ref", DefaultConfigFile), "workspaces: [")
	writeStrategyConfig(t, path, work.repositories("reset")+
		"workspaces:\n  ref:\n    type: config\n    path: ref\n    sync:\n      recursive: true\n")
	t.Chdir(dir)

	cmd := CommandFactory{}.newSyncCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"--config", path})
	err := cmd.Execute()
	if !work.kept(t) {
		t.Fatalf("reset a repository of unknown access (sync error %v)\n%s", err, out.String())
	}
	if !strings.Contains(errOut.String(), "Using 'pull' instead of 'reset'") {
		t.Fatalf("stderr does not explain the weaker strategy:\n%s", errOut.String())
	}
}

// The first child lists nothing to sync, but its declaration binds the second.
func TestRunChildSyncSharesDeclaredAccess(t *testing.T) {
	work := localWorkFixture(t)
	first, second := t.TempDir(), t.TempDir()
	writeStrategyConfig(t, filepath.Join(first, DefaultConfigFile),
		fmt.Sprintf("workspaces:\n  vendor:\n    path: %q\n    access: read-only\n", filepath.Dir(work.clone)))
	writeStrategyConfig(t, filepath.Join(second, DefaultConfigFile), work.repositories("reset"))

	var out bytes.Buffer
	opts := recursiveSyncOpts{
		MaxDepth:      1,
		Visited:       map[string]bool{},
		ReadOnlyPaths: make(repoPaths),
		AccessConfigs: &[]string{},
		Out:           &out,
		Parallel:      1,
	}
	runChildSync(context.Background(), first, opts)
	runChildSync(context.Background(), second, opts)
	if !work.kept(t) {
		t.Fatalf("reset a repository another child declared read-only\n%s", out.String())
	}
}

func TestSettleActions(t *testing.T) {
	root := t.TempDir()
	readOnly := filepath.Join(root, DefaultConfigFile)
	writeStrategyConfig(t, readOnly, "workspaces:\n  vendor:\n    path: vendor\n    access: read-only\n")
	broken := filepath.Join(t.TempDir(), "broken.yaml")
	writeStrategyConfig(t, broken, "workspaces: [")

	action := func(path string, kind reposync.ActionType, strategy reposync.Strategy) reposync.Action {
		return reposync.Action{
			Repo:     reposync.RepoSpec{Name: filepath.Base(path), TargetPath: filepath.Join(root, path)},
			Type:     kind,
			Strategy: strategy,
		}
	}
	ownDelete := action("vendor/old", reposync.ActionDelete, "")
	ownDelete.ReadOnly = true

	for _, tc := range []struct {
		name         string
		actions      []reposync.Action
		configs      []string
		want         []reposync.Strategy // one per kept action
		wantReadOnly bool
		wantWarnings int
	}{
		{
			name:    "writable repository keeps its strategy",
			actions: []reposync.Action{action("app", reposync.ActionUpdate, reposync.StrategyReset)},
			want:    []reposync.Strategy{reposync.StrategyReset},
		},
		{
			name:         "below a read-only entry",
			actions:      []reposync.Action{action("vendor/lib", reposync.ActionUpdate, reposync.StrategyReset)},
			want:         []reposync.Strategy{reposync.StrategyPull},
			wantReadOnly: true,
		},
		{
			name: "unknown access never discards work",
			actions: []reposync.Action{
				action("app", reposync.ActionUpdate, reposync.StrategyReset),
				action("lib", reposync.ActionUpdate, reposync.StrategyReset),
				action("docs", reposync.ActionUpdate, reposync.StrategyFetch),
				action("old", reposync.ActionDelete, ""),
			},
			configs:      []string{broken},
			want:         []reposync.Strategy{reposync.StrategyPull, reposync.StrategyPull, reposync.StrategyFetch},
			wantWarnings: 3,
		},
		{
			name: "orphan listed by another entry",
			actions: []reposync.Action{
				action("group", reposync.ActionDelete, ""),
				action("group/app", reposync.ActionDelete, ""),
				action("group/app", reposync.ActionUpdate, reposync.StrategyFetch),
			},
			want:         []reposync.Strategy{reposync.StrategyFetch},
			wantWarnings: 2,
		},
		{
			name:         "orphan of a writable workspace in a read-only one",
			actions:      []reposync.Action{action("vendor/old", reposync.ActionDelete, "")},
			want:         []reposync.Strategy{},
			wantWarnings: 1,
		},
		{
			name:         "a read-only workspace cleans up its own orphans",
			actions:      []reposync.Action{ownDelete},
			want:         []reposync.Strategy{""},
			wantReadOnly: true,
		},
		{
			name: "one of two workspaces sharing a directory may not delete",
			actions: []reposync.Action{
				ownDelete,
				action("vendor/old", reposync.ActionDelete, ""),
			},
			want:         []reposync.Strategy{},
			wantWarnings: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, warnings := settleActions(tc.actions, root, tc.configs)
			if len(warnings) != tc.wantWarnings {
				t.Errorf("warnings = %q, want %d", warnings, tc.wantWarnings)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("actions = %+v, want %d", got, len(tc.want))
			}
			for i, a := range got {
				if a.Strategy != tc.want[i] || a.ReadOnly != tc.wantReadOnly {
					t.Errorf("%s = %q read-only %v, want %q read-only %v", a.Repo.Name, a.Strategy, a.ReadOnly, tc.want[i], tc.wantReadOnly)
				}
			}
		})
	}
}

// An orphan goes away with its workspace's cleanup, unless another
// declaration still claims the directory or none of them can be read.
func TestWorkspaceSyncOrphanCleanup(t *testing.T) {
	const generated = "# AUTO-GENERATED by gz-git\nversion: 1\nkind: workspaces\nworkspaces:\n  old:\n    path: old\n"
	const generatedRepositories = "# AUTO-GENERATED by gz-git\nversion: 1\nkind: repositories\nrepositories:\n  - name: old\n    url: https://example.invalid/old.git\n"
	const tools = "workspaces:\n  tools:\n    path: tools\n    type: config\n"
	for _, tc := range []struct {
		name, orgAccess, root, outer, child string
		nested                              string // config in org/tools
		kept                                bool
		args                                []string
		warning                             string
		folder                              bool // the orphan is no git repository
	}{
		{name: "plain orphan"},
		{name: "folder without a repository", folder: true, kept: true, warning: "not a git repository"},
		{name: "folder without a repository, JSON", folder: true, kept: true, warning: "not a git repository", args: []string{"--output", "json"}},
		{name: "folder without a repository, later workspace fails", folder: true, kept: true, warning: "not a git repository", root: "  broken:\n    path: broken\n    type: git\n    url: https://example.invalid/broken.git\n    hooks:\n      before: [\"false\"]\n"},
		{name: "orphan in the generated list", child: generated},
		{name: "read-only workspace cleans up after itself", orgAccess: "read-only"},
		{name: "entry that syncs nothing", root: "  mine:\n    path: org/old\n", kept: true, warning: "declares a workspace there"},
		{name: "entry inside the orphan", root: "  mine:\n    path: org/old/nested\n", kept: true, warning: "declares a workspace there"},
		{name: "list the user maintains", child: "workspaces:\n  old:\n    path: old\n", kept: true, warning: "declares a workspace there"},
		{name: "orphan in the generated repository list", child: generatedRepositories},
		{name: "repository list the user maintains", child: "repositories:\n  - name: old\n    url: https://example.invalid/old.git\n", kept: true, warning: "declares a workspace there"},
		{name: "config workspace of the config the user maintains", child: tools, nested: "repositories:\n  - url: https://example.invalid/old.git\n    path: ../old\n", kept: true, warning: "declares a workspace there"},
		{name: "config workspace is broken", child: tools, nested: "workspaces: [", kept: true, warning: "cannot tell whether a config protects it"},
		{name: "config workspace declares something else", child: tools, nested: "parent: ..\nrepositories: []\n"},
		{name: "disabled repository of a list above", outer: "repositories:\n  - url: https://example.invalid/old.git\n    path: root/org/old\n    enabled: false\n", kept: true, warning: "declares a workspace there"},
		{name: "config above is read-only", outer: "workspaces:\n  all:\n    path: root\n    access: read-only\n", kept: true, warning: "declares it read-only"},
		{name: "config above is broken", outer: "workspaces: [", kept: true, warning: "cannot tell whether a config protects it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := testutil.TempWorktreeWithBareOrigin(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `[{"id":1,"name":"app","path":"app","path_with_namespace":"acme/app","default_branch":"master","http_url_to_repo":%[1]q,"ssh_url_to_repo":%[1]q}]`, fx.Origin)
			}))
			defer server.Close()

			top := t.TempDir()
			root := filepath.Join(top, "root")
			orphan := filepath.Join(root, "org", "old")
			writeStrategyConfig(t, filepath.Join(orphan, "notes.txt"), "orphan\n")
			if !tc.folder {
				if err := os.Mkdir(filepath.Join(orphan, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.outer != "" {
				writeStrategyConfig(t, filepath.Join(top, DefaultConfigFile), tc.outer)
			}
			child := filepath.Join(root, "org", DefaultConfigFile)
			if tc.child != "" {
				writeStrategyConfig(t, child, tc.child)
			}
			if tc.nested != "" {
				writeStrategyConfig(t, filepath.Join(root, "org", "tools", DefaultConfigFile), tc.nested)
			}
			path := filepath.Join(root, DefaultConfigFile)
			writeStrategyConfig(t, path, fmt.Sprintf("workspaces:\n  org:\n    path: org\n    access: %q\n"+
				"    source:\n      provider: gitlab\n      org: acme\n      baseURL: %s\n"+
				"    sync:\n      strategy: pull\n      cleanupOrphans: true\n", tc.orgAccess, server.URL)+tc.root)
			t.Chdir(root)

			cmd := CommandFactory{}.newSyncCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"--config", path}, tc.args...))
			err := cmd.Execute()
			if _, statErr := os.Stat(orphan); (statErr == nil) != tc.kept {
				t.Fatalf("orphan kept = %v, want %v (sync error %v)\n%s", statErr == nil, tc.kept, err, out.String())
			}
			if !strings.Contains(out.String(), tc.warning) {
				t.Errorf("output does not say %q:\n%s", tc.warning, out.String())
			}
			if strings.HasPrefix(tc.child, "# AUTO-GENERATED") {
				list, readErr := os.ReadFile(child)
				if readErr != nil || strings.Contains(string(list), "name: old") {
					t.Errorf("generated list still names the orphan (%v):\n%s", readErr, list)
				}
			}
		})
	}
}

// Every child is known before the first one syncs, a broken one included.
func TestSyncChildWorkspacesReadsSiblingsFirst(t *testing.T) {
	for _, tc := range []struct {
		name, sibling string
		wantUnknown   bool
	}{
		{name: "read-only in a later sibling", sibling: "workspaces:\n  vendor:\n    path: %q\n    access: read-only\n"},
		{name: "later sibling is broken", sibling: "workspaces: [ %q", wantUnknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := localWorkFixture(t)
			first, second := t.TempDir(), t.TempDir()
			writeStrategyConfig(t, filepath.Join(first, DefaultConfigFile), work.repositories("reset"))
			writeStrategyConfig(t, filepath.Join(second, DefaultConfigFile), fmt.Sprintf(tc.sibling, filepath.Dir(work.clone)))

			var out bytes.Buffer
			result := reposync.ExecutionResult{Succeeded: []reposync.ActionResult{
				{Action: reposync.Action{Repo: reposync.RepoSpec{Name: "first", TargetPath: first}}},
				{Action: reposync.Action{Repo: reposync.RepoSpec{Name: "second", TargetPath: second}}},
			}}
			syncChildWorkspaces(context.Background(), result, recursiveSyncOpts{
				MaxDepth: 1, Visited: map[string]bool{}, Out: &out, Parallel: 1,
			})
			if !work.kept(t) {
				t.Fatalf("reset a repository a sibling config covers\n%s", out.String())
			}
			if got := strings.Contains(out.String(), "access cannot be determined"); got != tc.wantUnknown {
				t.Errorf("reported unknown access = %v, want %v\n%s", got, tc.wantUnknown, out.String())
			}
		})
	}
}

// Unknown access neither lifts the recorded push restriction nor lets the
// same run push.
func TestUnknownAccessKeepsMarkerAndSkipsPush(t *testing.T) {
	ctx := context.Background()
	work := localWorkFixture(t)
	if err := config.RecordWorkspaceReadOnly(ctx, work.clone); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "broken.yaml")
	writeStrategyConfig(t, broken, "workspaces: [")

	actions, unknown, _ := settleActions([]reposync.Action{{
		Repo: reposync.RepoSpec{Name: "app", TargetPath: work.clone}, Type: reposync.ActionUpdate, Strategy: reposync.StrategyPull,
	}}, "", []string{broken})
	result := reposync.ExecutionResult{Succeeded: []reposync.ActionResult{{Action: actions[0]}}}
	if err := recordReadOnlyWorkspaceAccess(ctx, result, "", unknown); err != nil {
		t.Fatal(err)
	}
	if access, _, err := config.WorkspacePushAccess(work.clone); err != nil || !access.IsReadOnly() {
		t.Errorf("push access = %q, %v, want the recorded read-only", access, err)
	}
	targets := collectPushTargets(result, "", []string{broken})
	if len(targets) != 1 || targets[0].ReadOnly || targets[0].AccessErr == nil {
		t.Errorf("push targets = %+v, want one of unknown access", targets)
	}
}
