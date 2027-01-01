// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

const flatStrategyRepos = `repositories:
  - name: plain
    url: https://github.com/team/plain.git
  - name: nested
    url: https://github.com/team/nested.git
    sync:
      strategy: fetch
  - name: direct
    url: https://github.com/team/direct.git
    strategy: rebase
    sync:
      strategy: fetch
`

func writeStrategyConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// plannedStrategies maps each planned repository to the strategy it runs with.
func plannedStrategies(actions []reposync.Action) map[string]reposync.Strategy {
	got := make(map[string]reposync.Strategy, len(actions))
	for _, action := range actions {
		got[action.Repo.Name] = action.Strategy
	}
	return got
}

func TestFlatLoaderStrategyPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, parent, child string
		want                reposync.Strategy
		declared            bool
	}{
		{name: "none declared", want: reposync.StrategyPull},
		{name: "strategy", child: "strategy: reset\nsync:\n  strategy: fetch\n", want: reposync.StrategyReset, declared: true},
		{name: "sync.strategy", child: "sync:\n  strategy: reset\ndefaults:\n  sync:\n    strategy: fetch\n", want: reposync.StrategyReset, declared: true},
		{name: "defaults.sync.strategy", child: "defaults:\n  sync:\n    strategy: reset\n", want: reposync.StrategyReset, declared: true},
		{name: "parent", parent: "defaults:\n  sync:\n    strategy: reset\n", want: reposync.StrategyReset, declared: true},
		{name: "nearest declaration", parent: "strategy: pull\n", child: "defaults:\n  sync:\n    strategy: reset\n", want: reposync.StrategyReset, declared: true},
		{name: "workspace parent reads nested spelling first", parent: "strategy: pull\nsync:\n  strategy: reset\n", want: reposync.StrategyReset, declared: true},
		{name: "parent declares none", parent: "parallel: 2\n", want: reposync.StrategyPull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "child", DefaultConfigFile)
			child := tc.child
			if tc.parent != "" {
				writeStrategyConfig(t, filepath.Join(root, DefaultConfigFile), tc.parent)
				child = "parent: ../\n" + child
			}
			writeStrategyConfig(t, path, child+flatStrategyRepos)

			data := loadFlatParity(t, path)
			if data.StrategyDeclared != tc.declared {
				t.Errorf("StrategyDeclared = %v, want %v", data.StrategyDeclared, tc.declared)
			}
			got := plannedStrategies(createActionsFromFlatConfig(data.Plan, filepath.Dir(path)))
			for name, want := range map[string]reposync.Strategy{
				"plain":  tc.want,
				"nested": reposync.StrategyFetch,
				"direct": reposync.StrategyRebase,
			} {
				if got[name] != want {
					t.Errorf("%s strategy = %q, want %q", name, got[name], want)
				}
			}
		})
	}
}

// An unknown strategy must stop the load, not fall back to another one.
func TestFlatLoaderRejectsUnresolvableStrategy(t *testing.T) {
	for _, tc := range []struct{ name, child, want string }{
		{"missing parent", "parent: ../missing.yaml\n", "missing.yaml"},
		{"cyclic parent", "parent: ./\n", "circular parent reference"},
		{"unsupported default", "defaults:\n  sync:\n    strategy: mirror\n", `unknown strategy "mirror"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), DefaultConfigFile)
			writeStrategyConfig(t, path, tc.child+flatStrategyRepos)
			_, err := FileSpecLoader{}.Load(context.Background(), path)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestConfigWorkspaceStrategyForFlatChild(t *testing.T) {
	pull := &config.SyncConfig{Recursive: true, Strategy: "pull"}
	plain := &config.SyncConfig{Recursive: true}
	rootFetch := &config.DefaultsConfig{Sync: &config.SyncDefaults{Strategy: "fetch"}}

	for _, tc := range []struct {
		name, parent, child, override string
		workspace                     config.Workspace
		defaults                      *config.DefaultsConfig
		wantPlain, wantDirect         reposync.Strategy
	}{
		{name: "workspace fills in", workspace: config.Workspace{Sync: pull}, defaults: rootFetch, wantPlain: reposync.StrategyPull, wantDirect: reposync.StrategyRebase},
		{name: "root defaults fill in", workspace: config.Workspace{Sync: plain}, defaults: rootFetch, wantPlain: reposync.StrategyFetch, wantDirect: reposync.StrategyRebase},
		{name: "child declaration wins", child: "strategy: pull\n", workspace: config.Workspace{Sync: plain}, defaults: rootFetch, wantPlain: reposync.StrategyPull, wantDirect: reposync.StrategyRebase},
		{name: "workspace wins over inherited", parent: "strategy: reset\n", workspace: config.Workspace{Sync: pull}, wantPlain: reposync.StrategyPull, wantDirect: reposync.StrategyRebase},
		{name: "inherited wins over root defaults", parent: "strategy: pull\n", workspace: config.Workspace{Sync: plain}, defaults: rootFetch, wantPlain: reposync.StrategyPull, wantDirect: reposync.StrategyRebase},
		{name: "child wins over workspace", parent: "strategy: reset\n", child: "strategy: fetch\n", workspace: config.Workspace{Sync: pull}, wantPlain: reposync.StrategyFetch, wantDirect: reposync.StrategyRebase},
		{name: "override wins", child: "strategy: reset\n", override: "pull", workspace: config.Workspace{Sync: plain}, wantPlain: reposync.StrategyPull, wantDirect: reposync.StrategyPull},
		{name: "read-only always pulls", child: "strategy: reset\n", override: "reset", workspace: config.Workspace{Sync: plain, Access: config.WorkspaceAccessReadOnly}, wantPlain: reposync.StrategyPull, wantDirect: reposync.StrategyPull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			child := tc.child
			if tc.parent != "" {
				writeStrategyConfig(t, filepath.Join(root, DefaultConfigFile), tc.parent)
				child = "parent: ../\n" + child
			}
			writeStrategyConfig(t, filepath.Join(root, "child", DefaultConfigFile), child+flatStrategyRepos)
			ws := tc.workspace
			ws.Path = "child"
			cfg := &config.Config{
				ConfigPath: filepath.Join(root, DefaultConfigFile),
				Defaults:   tc.defaults,
				Workspaces: map[string]*config.Workspace{"child": &ws},
			}
			var out bytes.Buffer
			actions, err := planConfigWorkspacesWithDryRun(context.Background(), cfg, root, &out, tc.override, true, new([]reposync.KeptDirectory))
			if err != nil {
				t.Fatalf("plan: %v\n%s", err, out.String())
			}
			got := plannedStrategies(actions)
			if got["plain"] != tc.wantPlain || got["direct"] != tc.wantDirect {
				t.Fatalf("strategies = %v, want plain %q and direct %q", got, tc.wantPlain, tc.wantDirect)
			}
		})
	}
}

// The workspace config's own top-level strategy reaches its workspaces, and the
// nearest file in its parent chain wins whichever spelling it uses.
func TestWorkspaceConfigStrategySpellings(t *testing.T) {
	for _, tc := range []struct {
		name, parent, root string
		want               reposync.Strategy
		wantErr            bool
	}{
		{name: "none declared", want: reposync.StrategyPull},
		{name: "strategy", root: "strategy: reset\n", want: reposync.StrategyReset},
		{name: "nested spelling first", root: "strategy: pull\ndefaults:\n  sync:\n    strategy: reset\n", want: reposync.StrategyReset},
		{name: "inherited strategy", parent: "strategy: reset\n", want: reposync.StrategyReset},
		{name: "strategy over inherited sync.strategy", parent: "sync:\n  strategy: pull\n", root: "strategy: reset\n", want: reposync.StrategyReset},
		{name: "defaults over inherited sync.strategy", parent: "sync:\n  strategy: pull\n", root: "defaults:\n  sync:\n    strategy: reset\n", want: reposync.StrategyReset},
		{name: "unsupported strategy", root: "strategy: mirror\n", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "root")
			body := tc.root
			if tc.parent != "" {
				writeStrategyConfig(t, filepath.Join(base, DefaultConfigFile), tc.parent)
				body = "parent: ../\n" + body
			}
			writeStrategyConfig(t, filepath.Join(root, "child", DefaultConfigFile), flatStrategyRepos)
			writeStrategyConfig(t, filepath.Join(root, DefaultConfigFile), body+`workspaces:
  child:
    type: config
    path: child
    sync:
      recursive: true
  app:
    type: git
    path: app
    url: https://github.com/team/app.git
`)
			cfg, err := config.LoadConfigRecursive(root, DefaultConfigFile)
			if err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer
			flat, flatErr := planConfigWorkspacesWithDryRun(context.Background(), cfg, root, &out, "", true, new([]reposync.KeptDirectory))
			git, gitErr := planGitWorkspaces(context.Background(), cfg, root, nil, &out, "", true)
			if (flatErr != nil) != tc.wantErr || (gitErr != nil) != tc.wantErr {
				t.Fatalf("plan errors = %v, %v, want error %v\n%s", flatErr, gitErr, tc.wantErr, out.String())
			}
			if tc.wantErr {
				return
			}
			got := plannedStrategies(append(flat, git...))
			if got["plain"] != tc.want || got["app"] != tc.want {
				t.Fatalf("strategies = %v, want plain and app %q\n%s", got, tc.want, out.String())
			}
		})
	}
}

// localWork is a clone holding an unpushed commit and an uncommitted edit.
type localWork struct {
	clone, origin, head, edit string
}

func localWorkFixture(t *testing.T) localWork {
	t.Helper()
	fx := testutil.TempWorktreeWithBareOrigin(t)
	readme := filepath.Join(fx.Clone, "README.md")
	if err := os.WriteFile(readme, []byte("unpushed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, fx.Clone, "commit", "-am", "unpushed")
	head, err := gitOutputE(fx.Clone, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	const edit = "uncommitted\n"
	if err := os.WriteFile(readme, []byte(edit), 0o600); err != nil {
		t.Fatal(err)
	}
	return localWork{clone: fx.Clone, origin: fx.Origin, head: head, edit: edit}
}

func (w localWork) repositories(strategy string) string {
	body := fmt.Sprintf("repositories:\n  - name: app\n    url: %q\n    path: %q\n", w.origin, w.clone)
	if strategy != "" {
		body += "    strategy: " + strategy + "\n"
	}
	return body
}

// kept reports whether both the commit and the edit are still in place.
func (w localWork) kept(t *testing.T) bool {
	t.Helper()
	head, err := gitOutputE(w.clone, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(w.clone, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	return head == w.head && string(content) == w.edit
}

func TestWorkspaceSyncFlatStrategyProtectsLocalWork(t *testing.T) {
	for _, tc := range []struct {
		name, config, repoStrategy string
		args                       []string
		wantErr, wantKept          bool
	}{
		// The control shows that the fixture loses its work under reset.
		{name: "declared reset", config: "strategy: reset\n"},
		{name: "undeclared pulls", wantKept: true},
		{name: "declared skip", config: "strategy: skip\n", wantKept: true},
		{name: "defaults.sync.strategy pull", config: "defaults:\n  sync:\n    strategy: pull\n", wantKept: true},
		{name: "--strategy pull over declared resets", config: "strategy: reset\n", repoStrategy: "reset", args: []string{"--strategy", "pull"}, wantKept: true},
		{name: "unsupported declaration", config: "strategy: mirror\n", args: []string{"--strategy", "pull"}, wantErr: true, wantKept: true},
		{name: "invalid --strategy", args: []string{"--strategy", "pul"}, wantErr: true, wantKept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := localWorkFixture(t)
			dir := t.TempDir()
			path := filepath.Join(dir, DefaultConfigFile)
			writeStrategyConfig(t, path, "version: 1\nkind: repositories\n"+tc.config+work.repositories(tc.repoStrategy))
			t.Chdir(dir)

			cmd := CommandFactory{}.newSyncCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"--config", path}, tc.args...))
			if err := cmd.Execute(); (err != nil) != tc.wantErr {
				t.Fatalf("sync error = %v, want error %v\n%s", err, tc.wantErr, out.String())
			}
			if got := work.kept(t); got != tc.wantKept {
				t.Fatalf("local work kept = %v, want %v\n%s", got, tc.wantKept, out.String())
			}
		})
	}
}

func TestRunChildSyncOverridesRepositoryStrategy(t *testing.T) {
	work := localWorkFixture(t)
	child := t.TempDir()
	writeStrategyConfig(t, filepath.Join(child, DefaultConfigFile), "strategy: reset\n"+work.repositories("reset"))

	var out bytes.Buffer
	runChildSync(context.Background(), child, recursiveSyncOpts{
		MaxDepth: 1,
		Visited:  map[string]bool{},
		Out:      &out,
		Strategy: "pull",
		Parallel: 1,
	})
	if !work.kept(t) {
		t.Fatalf("--strategy pull lost local work in a child config\n%s", out.String())
	}
}

// A read-only workspace stays read-only for the configs found inside it, even
// against --strategy reset.
func TestSyncChildWorkspacesKeepsReadOnlyAccess(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("readOnly=%v", readOnly), func(t *testing.T) {
			work := localWorkFixture(t)
			child := t.TempDir()
			writeStrategyConfig(t, filepath.Join(child, DefaultConfigFile), "strategy: reset\n"+work.repositories("reset"))

			var out bytes.Buffer
			syncChildWorkspaces(context.Background(), reposync.ExecutionResult{
				Succeeded: []reposync.ActionResult{{Action: reposync.Action{
					Repo:     reposync.RepoSpec{Name: "child", TargetPath: child},
					ReadOnly: readOnly,
				}}},
			}, recursiveSyncOpts{
				MaxDepth: 1,
				Visited:  map[string]bool{},
				Out:      &out,
				Strategy: "reset",
				Parallel: 1,
			})
			if got := work.kept(t); got != readOnly {
				t.Fatalf("local work kept = %v, want %v\n%s", got, readOnly, out.String())
			}
		})
	}
}

// pull must keep commits that exist only locally even when the tree is clean,
// where nothing warns about them.
func TestWorkspaceSyncFlatPullKeepsUnpushedCommit(t *testing.T) {
	work := localWorkFixture(t)
	runGit(t, work.clone, "checkout", "--", "README.md")
	dir := t.TempDir()
	path := filepath.Join(dir, DefaultConfigFile)
	writeStrategyConfig(t, path, "sync:\n  strategy: pull\n"+work.repositories(""))
	t.Chdir(dir)

	cmd := CommandFactory{}.newSyncCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--config", path})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("sync: %v\n%s", err, out.String())
	}
	head, err := gitOutputE(work.clone, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if head != work.head {
		t.Fatalf("HEAD = %s, want unpushed commit %s\n%s", head, work.head, out.String())
	}
}

// A repository outside the tree is read-only for push once any config of the
// run lists it under a read-only workspace, in whichever order they sync. Only
// finish lifts an earlier record, once every config was read.
func TestSyncChildWorkspacesRecordsReadOnlyAccess(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readOnly []bool // access of each child listing the same repository
		want     config.WorkspaceAccess
	}{
		{name: "writable", readOnly: []bool{false}},
		{name: "read-only", readOnly: []bool{true}, want: config.WorkspaceAccessReadOnly},
		{name: "read-only first", readOnly: []bool{true, false}, want: config.WorkspaceAccessReadOnly},
		{name: "read-only last", readOnly: []bool{false, true}, want: config.WorkspaceAccessReadOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := testutil.TempWorktreeWithBareOrigin(t)
			work := localWork{clone: fx.Clone, origin: fx.Origin}
			// A record left by an earlier run must not outlive its workspace.
			if err := config.RecordWorkspaceReadOnly(context.Background(), fx.Clone); err != nil {
				t.Fatal(err)
			}

			var result reposync.ExecutionResult
			for _, readOnly := range tc.readOnly {
				child := t.TempDir()
				writeStrategyConfig(t, filepath.Join(child, DefaultConfigFile), work.repositories(""))
				result.Succeeded = append(result.Succeeded, reposync.ActionResult{Action: reposync.Action{
					Repo:     reposync.RepoSpec{Name: "child", TargetPath: child},
					ReadOnly: readOnly,
				}})
			}

			var out bytes.Buffer
			deferred := newDeferredSync()
			accessConfigs := []string{}
			syncChildWorkspaces(context.Background(), result, recursiveSyncOpts{
				MaxDepth:      1,
				Visited:       map[string]bool{},
				Out:           &out,
				Parallel:      1,
				AccessConfigs: &accessConfigs,
				Deferred:      deferred,
			})
			got, _, err := config.WorkspacePushAccess(fx.Clone)
			if err != nil {
				t.Fatal(err)
			}
			if !got.IsReadOnly() {
				t.Fatalf("push access before finish = %q, want read-only\n%s", got, out.String())
			}

			if _, err := deferred.finish(context.Background(), &out, accessConfigs, reposync.RunOptions{Parallel: 1}); err != nil {
				t.Fatalf("finish: %v\n%s", err, out.String())
			}
			got, _, err = config.WorkspacePushAccess(fx.Clone)
			if err != nil {
				t.Fatal(err)
			}
			if got.IsReadOnly() != tc.want.IsReadOnly() {
				t.Fatalf("push access = %q, want %q\n%s", got, tc.want, out.String())
			}
		})
	}
}

// Listing one child twice syncs it once, and read-only access wins.
func TestSyncChildWorkspacesMergesDuplicateChildren(t *testing.T) {
	work := localWorkFixture(t)
	child := t.TempDir()
	writeStrategyConfig(t, filepath.Join(child, DefaultConfigFile), work.repositories("reset"))

	var result reposync.ExecutionResult
	for _, readOnly := range []bool{true, false} {
		result.Succeeded = append(result.Succeeded, reposync.ActionResult{Action: reposync.Action{
			Repo:     reposync.RepoSpec{Name: "child", TargetPath: child},
			ReadOnly: readOnly,
		}})
	}
	var out bytes.Buffer
	syncChildWorkspaces(context.Background(), result, recursiveSyncOpts{
		MaxDepth: 1,
		Visited:  map[string]bool{},
		Out:      &out,
		Parallel: 1,
	})
	if !work.kept(t) {
		t.Fatalf("duplicate writable entry reset a read-only child\n%s", out.String())
	}
	if got := strings.Count(out.String(), "Syncing child workspace"); got != 1 {
		t.Fatalf("child synced %d times, want 1\n%s", got, out.String())
	}
}

// A git workspace nested in a config workspace follows the same order as a
// repositories list there.
func TestConfigWorkspaceStrategyForNestedGitWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name, parent, child, entry, root, override string
		access                                     config.WorkspaceAccess
		want                                       reposync.Strategy
	}{
		{name: "none declared", want: reposync.StrategyPull},
		{name: "entry", entry: "reset", root: "fetch", want: reposync.StrategyReset},
		{name: "root config", root: "reset", want: reposync.StrategyReset},
		{name: "child over entry", child: "strategy: fetch\n", entry: "reset", want: reposync.StrategyFetch},
		{name: "entry over inherited", parent: "strategy: pull\n", entry: "reset", want: reposync.StrategyReset},
		{name: "inherited over root config", parent: "strategy: reset\n", root: "pull", want: reposync.StrategyReset},
		{name: "override", entry: "pull", override: "reset", want: reposync.StrategyReset},
		{name: "read-only", entry: "reset", access: config.WorkspaceAccessReadOnly, want: reposync.StrategyPull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "root")
			child := tc.child
			if tc.parent != "" {
				writeStrategyConfig(t, filepath.Join(base, "shared.yaml"), tc.parent)
				child = "parent: ../../shared.yaml\n" + child
			}
			writeStrategyConfig(t, filepath.Join(root, "child", DefaultConfigFile), child+`workspaces:
  app:
    type: git
    path: app
    url: https://github.com/team/app.git
`)
			cfg := &config.Config{
				ConfigPath: filepath.Join(root, DefaultConfigFile),
				Strategy:   tc.root,
				Workspaces: map[string]*config.Workspace{"child": {
					Path:   "child",
					Access: tc.access,
					Sync:   &config.SyncConfig{Recursive: true, Strategy: tc.entry},
				}},
			}
			var out bytes.Buffer
			actions, err := planConfigWorkspacesWithDryRun(context.Background(), cfg, root, &out, tc.override, true, new([]reposync.KeptDirectory))
			if err != nil {
				t.Fatalf("plan: %v\n%s", err, out.String())
			}
			if got := plannedStrategies(actions)["app"]; got != tc.want {
				t.Fatalf("app strategy = %q, want %q\n%s", got, tc.want, out.String())
			}
		})
	}
}

// inheritWorkspaceStrategy feeds the git and the forge planner alike, and both
// read the result through workspaceSyncStrategy.
func TestInheritWorkspaceStrategyReachesForgeWorkspace(t *testing.T) {
	child := &config.Config{}
	entry := &config.Workspace{Sync: &config.SyncConfig{Strategy: "pull"}}
	inheritWorkspaceStrategy(child, entry, nil)
	got, err := workspaceSyncStrategy(&config.Workspace{Type: config.WorkspaceTypeForge}, child, "")
	if err != nil || got != reposync.StrategyPull {
		t.Fatalf("strategy = %q, %v, want %q", got, err, reposync.StrategyPull)
	}
}

func TestDeduplicateActionsKeepsReadOnly(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	// The repository does not exist yet; only its parent does.
	writable := reposync.Action{
		Repo:     reposync.RepoSpec{Name: "app", TargetPath: filepath.Join(dir, "app")},
		Strategy: reposync.StrategyReset,
	}
	readOnly := reposync.Action{
		Repo:     reposync.RepoSpec{Name: "app", TargetPath: filepath.Join(link, "app")},
		Strategy: reposync.StrategyPull,
		ReadOnly: true,
	}
	for name, actions := range map[string][]reposync.Action{
		"writable first":  {writable, readOnly},
		"read-only first": {readOnly, writable},
	} {
		got := deduplicateActions(actions, dir)
		if len(got) != 1 || !got[0].ReadOnly || got[0].Strategy != reposync.StrategyPull {
			t.Errorf("%s: got %+v, want one read-only pull", name, got)
		}
	}
	if got := deduplicateActions([]reposync.Action{writable, writable}, dir); len(got) != 1 || got[0].ReadOnly {
		t.Errorf("writable twice: got %+v, want one writable action", got)
	}
}

const readOnlyAppWorkspace = `workspaces:
  app:
    type: git
    path: %q
    url: %q
    access: read-only
`

// A root entry is planned before the config workspaces, so the writable
// listing comes first here.
func TestWorkspaceSyncReadOnlyWinsOverWritableListing(t *testing.T) {
	work := localWorkFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, DefaultConfigFile)
	writeStrategyConfig(t, filepath.Join(dir, "ref", DefaultConfigFile), work.repositories("reset"))
	writeStrategyConfig(t, path, work.repositories("reset")+`workspaces:
  ref:
    type: config
    path: ref
    access: read-only
    sync:
      recursive: true
`)
	t.Chdir(dir)

	cmd := CommandFactory{}.newSyncCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--config", path})
	// pull skips or fails on the edited tree; only the kept work matters.
	err := cmd.Execute()
	if !work.kept(t) {
		t.Fatalf("writable listing reset a read-only repository (sync error %v)\n%s", err, out.String())
	}
	access, _, accessErr := config.WorkspacePushAccess(work.clone)
	if accessErr != nil || !access.IsReadOnly() {
		t.Fatalf("push access = %q, %v, want read-only\n%s", access, accessErr, out.String())
	}
}

func TestRunChildSyncReadOnlyWinsInsideOneConfig(t *testing.T) {
	work := localWorkFixture(t)
	child := t.TempDir()
	writeStrategyConfig(t, filepath.Join(child, DefaultConfigFile),
		work.repositories("reset")+fmt.Sprintf(readOnlyAppWorkspace, work.clone, work.origin))

	var out bytes.Buffer
	runChildSync(context.Background(), child, recursiveSyncOpts{
		MaxDepth:      1,
		Visited:       map[string]bool{},
		ReadOnlyPaths: make(repoPaths),
		Out:           &out,
		Parallel:      1,
	})
	if !work.kept(t) {
		t.Fatalf("writable listing reset a read-only repository\n%s", out.String())
	}
}

// push must stay blocked after a failed or skipped sync, but a directory that
// is no repository must not pass the record on to the one around it.
func TestRecordReadOnlyWorkspaceAccessWithoutSuccess(t *testing.T) {
	fx := testutil.TempWorktreeWithBareOrigin(t)
	plain := filepath.Join(fx.Clone, "plain")
	if err := os.Mkdir(plain, 0o750); err != nil {
		t.Fatal(err)
	}
	result := func(path string, readOnly bool) []reposync.ActionResult {
		return []reposync.ActionResult{{Action: reposync.Action{
			Repo:     reposync.RepoSpec{Name: "app", TargetPath: path},
			Type:     reposync.ActionUpdate,
			ReadOnly: readOnly,
		}}}
	}
	for _, tc := range []struct {
		name   string
		result reposync.ExecutionResult
		want   bool
	}{
		{name: "missing", result: reposync.ExecutionResult{Failed: result(filepath.Join(fx.Clone, "missing"), true)}},
		{name: "plain directory", result: reposync.ExecutionResult{Failed: result(plain, true)}},
		{name: "writable failed", result: reposync.ExecutionResult{Failed: result(fx.Clone, false)}},
		{name: "read-only failed", result: reposync.ExecutionResult{Failed: result(fx.Clone, true)}, want: true},
		{name: "read-only skipped", result: reposync.ExecutionResult{Skipped: result(fx.Clone, true)}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := config.ClearWorkspaceAccessMarker(context.Background(), fx.Clone); err != nil {
				t.Fatal(err)
			}
			if err := recordReadOnlyWorkspaceAccess(context.Background(), tc.result, t.TempDir(), nil); err != nil {
				t.Fatal(err)
			}
			access, _, err := config.WorkspacePushAccess(fx.Clone)
			if err != nil {
				t.Fatal(err)
			}
			if access.IsReadOnly() != tc.want {
				t.Fatalf("push access = %q, want read-only %v", access, tc.want)
			}
		})
	}
}
