// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// planConfigWorkspaces plans the config workspaces below configDir, as a sync
// whose root lists no repository itself does.
func planConfigWorkspaces(ctx context.Context, cfg *config.Config, configDir string, out io.Writer, strategyStr string) ([]reposync.Action, error) {
	return planConfigWorkspacesWithDryRun(ctx, cfg, configDir, out, strategyStr, false, new([]reposync.KeptDirectory))
}

func planConfigWorkspacesWithDryRun(ctx context.Context, cfg *config.Config, configDir string, out io.Writer, strategyStr string, dryRun bool, kept *[]reposync.KeptDirectory) ([]reposync.Action, error) {
	nodes, err := config.WalkConfigs(configDir, cfg)
	if err != nil {
		return nil, err
	}
	plan, err := configTreePlanner{out: out, strategyStr: strategyStr, dryRun: dryRun, kept: kept}.plan(ctx, nodes, nil)
	return plan.actions, errors.Join(err, plan.err)
}

// gitWorkspace is a workspaces entry for the repository name.
func gitWorkspace(name, url string) string {
	return fmt.Sprintf("  %s:\n    path: %s\n    url: %q\n", name, name, url)
}

// writeNestedTree writes configs, keyed by directory, below a new root.
func writeNestedTree(t *testing.T, configs map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for dir, body := range configs {
		writeSyncKindConfig(t, filepath.Join(root, filepath.FromSlash(dir)), body)
	}
	return root
}

// cloneWithLocalCommit clones origin and commits a file that origin lacks.
func cloneWithLocalCommit(t *testing.T, origin, dir string) {
	t.Helper()
	runGit(t, "", "clone", "-q", origin, dir)
	writeStrategyConfig(t, filepath.Join(dir, "local.txt"), "committed\n")
	runGit(t, dir, "add", "local.txt")
	runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "local")
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	head, err := gitOutputE(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse in %s: %v", dir, err)
	}
	return head
}

// listTree returns every path below root, without what is inside .git.
func listTree(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, path)
		if entry.Name() == ".git" {
			return fs.SkipDir
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}

// syncedRepos runs sync with JSON output and returns "name action" of each
// repository, sorted.
func syncedRepos(t *testing.T, root string, args ...string) []string {
	t.Helper()
	output, err := runSyncForExit(t, root, append([]string{"--format", "json"}, args...)...)
	if err != nil {
		t.Fatalf("sync %v: %v\n%s", args, err, output)
	}
	var result struct {
		Repos []SyncRepoJSON `json:"repositories"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("sync %v: %v\n%s", args, err, output)
	}
	repos := make([]string, 0, len(result.Repos))
	for _, repo := range result.Repos {
		repos = append(repos, repo.Name+" "+repo.Action)
	}
	slices.Sort(repos)
	return repos
}

// Sync acts on the repositories that status lists, and a preview names the ones
// that the real run then syncs without writing anything itself.
func TestNestedSyncMatchesStatusAndDryRun(t *testing.T) {
	origin := originWithConfig(t, "")
	root := writeNestedTree(t, map[string]string{
		".":        "workspaces:\n" + gitWorkspace("top", origin) + nestedEntry("kids", entryRecursive),
		"kids":     "workspaces:\n" + gitWorkspace("middle", origin) + nestedEntry("sub", entryRecursive),
		"kids/sub": listRepo("deep", "deep", origin, ""),
	})
	want := []string{"deep update", "middle update", "top update"}

	before := listTree(t, root)
	if got := syncedRepos(t, root, "--dry-run"); !slices.Equal(got, want) {
		t.Errorf("dry run = %v, want %v", got, want)
	}
	if after := listTree(t, root); !slices.Equal(after, before) {
		t.Errorf("dry run changed the tree: %v, want %v", after, before)
	}
	if got := syncedRepos(t, root); !slices.Equal(got, want) {
		t.Errorf("sync = %v, want %v", got, want)
	}

	cmd := CommandFactory{}.newStatusCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--config", filepath.Join(root, DefaultConfigFile), "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("status: %v\n%s", err, out.String())
	}
	var status struct {
		Results []struct {
			Path string `json:"path"`
		} `json:"results"`
	}
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatalf("status: %v\n%s", err, out.String())
	}
	listed := make([]string, 0, len(status.Results))
	for _, repo := range status.Results {
		listed = append(listed, accessPathKey(repo.Path, ""))
	}
	slices.Sort(listed)
	var cloned []string
	for _, path := range listTree(t, root) {
		if filepath.Base(path) == ".git" {
			cloned = append(cloned, accessPathKey(filepath.Dir(path), ""))
		}
	}
	slices.Sort(cloned)
	if len(cloned) != len(want) || !slices.Equal(listed, cloned) {
		t.Errorf("status lists %v, sync cloned %v", listed, cloned)
	}
}

// Only a declared reset may drop local work, whichever level declares it.
func TestNestedSyncDropsLocalWorkOnlyWhenDeclared(t *testing.T) {
	origin := originWithConfig(t, "")
	for _, tc := range []struct {
		name, top, middle string
		args              []string
		dropped           bool
	}{
		{name: "nothing declared", top: entryRecursive, middle: entryRecursive},
		{name: "reset two levels up", top: entryReset, middle: entryRecursive, dropped: true},
		{name: "reset one level up", top: entryRecursive, middle: entryReset, dropped: true},
		{name: "reset on the command line", top: entryRecursive, middle: entryRecursive, args: []string{"--strategy", "reset"}, dropped: true},
		{name: "reset below a read-only entry", top: entryReadOnly, middle: entryReset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeNestedTree(t, map[string]string{
				".":        "workspaces:\n" + nestedEntry("kids", tc.top),
				"kids":     "workspaces:\n" + nestedEntry("sub", tc.middle),
				"kids/sub": listRepo("deep", "deep", origin, ""),
			})
			deep := filepath.Join(root, "kids", "sub", "deep")
			cloneWithLocalCommit(t, origin, deep)
			writeStrategyConfig(t, filepath.Join(deep, "local.txt"), "edited\n")
			before := headOf(t, deep)

			output, err := runSyncForExit(t, root, tc.args...)

			if dropped := headOf(t, deep) != before; dropped != tc.dropped {
				t.Errorf("commit dropped = %v, want %v (sync error %v)\n%s", dropped, tc.dropped, err, output)
			}
			content, readErr := os.ReadFile(filepath.Join(deep, "local.txt"))
			if edited := readErr == nil && string(content) == "edited\n"; edited == tc.dropped {
				t.Errorf("edit kept = %v, want %v (sync error %v)\n%s", edited, !tc.dropped, err, output)
			}
		})
	}
}

// --push reaches the nested repositories, but never below a read-only entry.
func TestNestedSyncPushesOnlyWritableRepositories(t *testing.T) {
	for _, tc := range []struct {
		name, top, middle string
		pushed            bool
	}{
		{name: "writable", top: entryRecursive, middle: entryRecursive, pushed: true},
		{name: "read-only two levels up", top: entryReadOnly, middle: entryRecursive},
		{name: "read-only one level up", top: entryRecursive, middle: entryReadOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin := originWithConfig(t, "")
			root := writeNestedTree(t, map[string]string{
				".":        "workspaces:\n" + nestedEntry("kids", tc.top),
				"kids":     "workspaces:\n" + nestedEntry("sub", tc.middle),
				"kids/sub": listRepo("deep", "deep", origin, ""),
			})
			deep := filepath.Join(root, "kids", "sub", "deep")
			cloneWithLocalCommit(t, origin, deep)

			output, err := runSyncForExit(t, root, "--push")
			if err != nil {
				t.Errorf("sync: %v\n%s", err, output)
			}
			if pushed := headOf(t, origin) == headOf(t, deep); pushed != tc.pushed {
				t.Errorf("pushed = %v, want %v\n%s", pushed, tc.pushed, output)
			}
		})
	}
}

// A nested config deletes the orphans of its own forge workspace, and only in a
// run that knows the repositories of every config.
func TestNestedSyncDeletesDeclaredOrphans(t *testing.T) {
	repo := testutil.TempWorktreeWithBareOrigin(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `[{"id":1,"name":"app","path":"app","path_with_namespace":"g/app","default_branch":"master","http_url_to_repo":%[1]q,"ssh_url_to_repo":%[1]q}]`, repo.Origin)
	}))
	defer server.Close()
	forge := func(cleanup string) string {
		return fmt.Sprintf("workspaces:\n  org:\n    path: org\n    source:\n      provider: gitlab\n      org: first\n      baseURL: %s\n"+
			"    sync:\n      strategy: pull\n%s", server.URL, cleanup)
	}
	declared := forge("      cleanupOrphans: true\n")

	for _, tc := range []struct {
		name    string
		top     string // the entry of kids, entryRecursive when empty
		sub     string
		other   string // the config of kids/other, which is missing when empty
		deleted bool
		wantErr bool
	}{
		{name: "declared", sub: declared, other: "repositories: []\n", deleted: true},
		{name: "declared above only", top: entryRecursive + "      cleanupOrphans: true\n", sub: forge(""), other: "repositories: []\n"},
		{name: "another nested config lists it", sub: declared, other: listRepo("old", "../sub/org/old", repo.Origin, "")},
		{name: "read-only above", top: entryReadOnly, sub: declared, other: "repositories: []\n"},
		{name: "another nested config is missing", sub: declared, wantErr: true},
		{name: "another nested config is malformed", sub: declared, other: "repositories: [\n", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.top == "" {
				tc.top = entryRecursive
			}
			configs := map[string]string{
				".":        "workspaces:\n" + nestedEntry("kids", tc.top),
				"kids":     "workspaces:\n" + nestedEntry("other", entryRecursive) + nestedEntry("sub", entryRecursive),
				"kids/sub": tc.sub,
			}
			if tc.other != "" {
				configs["kids/other"] = tc.other
			}
			root := writeNestedTree(t, configs)
			orphan := filepath.Join(root, "kids", "sub", "org", "old")
			runGit(t, root, "clone", "-q", repo.Origin, orphan)

			output, err := runSyncForExit(t, root)
			if (err != nil) != tc.wantErr {
				t.Errorf("sync error = %v, want one: %v\n%s", err, tc.wantErr, output)
			}
			if _, statErr := os.Stat(orphan); (statErr != nil) != tc.deleted {
				t.Errorf("orphan deleted = %v, want %v\n%s", statErr != nil, tc.deleted, output)
			}
			if _, statErr := os.Stat(filepath.Join(root, "kids", "sub", "org", "app", ".git")); statErr != nil {
				t.Errorf("the forge repository was not synced: %v\n%s", statErr, output)
			}
		})
	}
}

// Recursion plans the nested configs of a repository too, without handing the
// strategy of the config above to them.
func TestRecursiveSyncPlansNestedConfigsOfRepository(t *testing.T) {
	good := originWithConfig(t, "")
	dev := testutil.TempWorktreeWithBareOrigin(t)
	files := map[string]string{
		".":        "workspaces:\n" + nestedEntry("kids", entryRecursive),
		"kids":     "workspaces:\n" + nestedEntry("sub", entryRecursive),
		"kids/sub": listRepo("deep", "deep", good, ""),
	}
	for _, dir := range slices.Sorted(maps.Keys(files)) {
		writeSyncKindConfig(t, filepath.Join(dev.Clone, filepath.FromSlash(dir)), files[dir])
	}
	writeStrategyConfig(t, filepath.Join(dev.Clone, ".gitignore"), "deep/\n")
	runGit(t, dev.Clone, "add", ".")
	runGit(t, dev.Clone, "commit", "-q", "-m", "configs")
	runGit(t, dev.Clone, "push", "-q", "origin", "HEAD")

	root := writeNestedTree(t, map[string]string{".": "strategy: reset\nworkspaces:\n" + gitWorkspace("dev", dev.Origin)})
	deep := filepath.Join(root, "dev", "kids", "sub", "deep")

	if output, err := runSyncForExit(t, root); err != nil {
		t.Fatalf("sync: %v\n%s", err, output)
	}
	if _, err := os.Stat(deep); err == nil {
		t.Error("a sync without recursion read the config of a repository")
	}
	if output, err := runSyncForExit(t, root, "--recurse-workspaces"); err != nil {
		t.Fatalf("recursive sync: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(deep, ".git")); err != nil {
		t.Fatalf("the nested repository was not cloned: %v", err)
	}

	runGit(t, deep, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "local")
	before := headOf(t, deep)
	if output, err := runSyncForExit(t, root, "--recurse-workspaces"); err != nil {
		t.Fatalf("second recursive sync: %v\n%s", err, output)
	}
	if got := headOf(t, deep); got != before {
		t.Error("the reset of the root config dropped a commit of the nested repository")
	}
}

// The config of a synced repository links the configs of its own workspaces, but
// must not replace one that a user wrote.
func TestRecursiveSyncKeepsConfigInPlaceOfLink(t *testing.T) {
	lib := testutil.TempWorktreeWithBareOrigin(t)
	dev := testutil.TempWorktreeWithBareOrigin(t)
	writeSyncKindConfig(t, dev.Clone, "workspaces:\n"+gitWorkspace("lib", lib.Origin)+"    configLink: ./shared.yaml\n")
	writeStrategyConfig(t, filepath.Join(dev.Clone, "shared.yaml"), "repositories: []\n")
	writeStrategyConfig(t, filepath.Join(dev.Clone, ".gitignore"), "lib/\n")
	runGit(t, dev.Clone, "add", ".")
	runGit(t, dev.Clone, "commit", "-q", "-m", "configs")
	runGit(t, dev.Clone, "push", "-q", "origin", "HEAD")

	const own = "# mine\nrepositories: []\n"
	nested := map[string]string{
		".": "workspaces:\n" + nestedEntry("kids", entryRecursive), "kids": "workspaces:\n" + gitWorkspace("dev", dev.Origin),
	}
	readOnly := map[string]string{
		".": "workspaces:\n" + nestedEntry("kids", entryReadOnly), "kids": "workspaces:\n" + gitWorkspace("dev", dev.Origin),
	}
	for _, tc := range []struct {
		name     string
		configs  map[string]string
		dev      string
		own      string // the config in lib before the sync, if any
		link     bool   // lib holds a link to another file before the sync
		wantLink bool
	}{
		{name: "repository of the root", configs: map[string]string{".": "workspaces:\n" + gitWorkspace("dev", dev.Origin)}, dev: "dev", own: own},
		{name: "nested repository", configs: nested, dev: "kids/dev", own: own},
		{name: "read-only above", configs: readOnly, dev: "kids/dev", own: own},
		{name: "no config there", configs: nested, dev: "kids/dev", wantLink: true},
		{name: "another link there", configs: nested, dev: "kids/dev", link: true, wantLink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeNestedTree(t, tc.configs)
			dir := filepath.Join(root, filepath.FromSlash(tc.dev))
			runGit(t, root, "clone", "-q", dev.Origin, dir)
			runGit(t, root, "clone", "-q", lib.Origin, filepath.Join(dir, "lib"))
			file := filepath.Join(dir, "lib", DefaultConfigFile)
			if tc.own != "" {
				writeStrategyConfig(t, file, tc.own)
			}
			if tc.link {
				if err := os.Symlink(filepath.Join(root, DefaultConfigFile), file); err != nil {
					t.Fatal(err)
				}
			}

			output, err := runSyncForExit(t, root, "--recurse-workspaces")
			if err != nil {
				t.Errorf("sync: %v\n%s", err, output)
			}
			if isLink, linkErr := config.IsConfigSymlink(file); linkErr != nil || isLink != tc.wantLink {
				t.Errorf("config is a symlink: %v, error = %v, want %v\n%s", isLink, linkErr, tc.wantLink, output)
			}
			if tc.own != "" {
				if got, readErr := os.ReadFile(file); readErr != nil || string(got) != tc.own {
					t.Errorf("config = %q, error = %v, want it unchanged", got, readErr)
				}
			}
			if tc.wantLink {
				if got, readErr := os.ReadFile(file); readErr != nil || string(got) != "repositories: []\n" {
					t.Errorf("linked config = %q, error = %v, want that of shared.yaml", got, readErr)
				}
			}
			if got := strings.Contains(output, "Not linking"); got == tc.wantLink {
				t.Errorf("output reports a skipped link: %v\n%s", got, output)
			}
		})
	}
}

// originWithFiles is a repository that holds files, keyed by path.
func originWithFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	fx := testutil.TempWorktreeWithBareOrigin(t)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		writeStrategyConfig(t, filepath.Join(fx.Clone, filepath.FromSlash(name)), files[name])
	}
	runGit(t, fx.Clone, "add", ".")
	runGit(t, fx.Clone, "commit", "-q", "-m", "files")
	runGit(t, fx.Clone, "push", "-q", "origin", "HEAD")
	return fx.Origin
}

// A before hook may write the config of its workspace. The link must not
// replace that either, and the repository is synced all the same. The
// repository is reached at the second level of the recursion.
func TestRecursiveSyncKeepsConfigWrittenByHook(t *testing.T) {
	lib := testutil.TempWorktreeWithBareOrigin(t)
	writeStrategyConfig(t, filepath.Join(lib.Clone, ".gitignore"), DefaultConfigFile+"\n")
	runGit(t, lib.Clone, "add", ".")
	runGit(t, lib.Clone, "commit", "-q", "-m", "ignore the config")
	runGit(t, lib.Clone, "push", "-q", "origin", "HEAD")

	const own = "# from the hook\nrepositories: []\n"
	inner := originWithFiles(t, map[string]string{
		DefaultConfigFile: "workspaces:\n" + gitWorkspace("lib", lib.Origin) +
			"    configLink: ./shared.yaml\n    hooks:\n      before:\n        - cp own.yaml lib/" + DefaultConfigFile + "\n",
		"shared.yaml": "repositories: []\n",
		"own.yaml":    own,
		".gitignore":  "lib/\n",
	})
	outer := originWithFiles(t, map[string]string{
		DefaultConfigFile: "workspaces:\n" + gitWorkspace("inner", inner),
		".gitignore":      "inner/\n",
	})
	root := writeNestedTree(t, map[string]string{".": "workspaces:\n" + gitWorkspace("outer", outer)})
	dir := filepath.Join(root, "outer", "inner", "lib")
	runGit(t, root, "clone", "-q", outer, filepath.Join(root, "outer"))
	runGit(t, root, "clone", "-q", inner, filepath.Join(root, "outer", "inner"))
	runGit(t, root, "clone", "-q", lib.Origin, dir)
	runGit(t, lib.Clone, "commit", "-q", "--allow-empty", "-m", "next")
	runGit(t, lib.Clone, "push", "-q", "origin", "HEAD")

	output, err := runSyncForExit(t, root, "--recurse-workspaces", "--recursive-depth", "5")
	if err != nil {
		t.Errorf("sync: %v\n%s", err, output)
	}
	file := filepath.Join(dir, DefaultConfigFile)
	if isLink, linkErr := config.IsConfigSymlink(file); linkErr != nil || isLink {
		t.Errorf("config is a symlink: %v, error = %v\n%s", isLink, linkErr, output)
	}
	if got, readErr := os.ReadFile(file); readErr != nil || string(got) != own {
		t.Errorf("config = %q, error = %v, want that of the hook\n%s", got, readErr, output)
	}
	if headOf(t, dir) != headOf(t, lib.Clone) {
		t.Errorf("the repository was not updated\n%s", output)
	}
}

// A forge workspace that keeps the config of a user is synced like the others,
// and its orphan cleanup spares what that config declares, itself or through a
// config workspace.
func TestRecursiveSyncKeepsConfigOfForgeWorkspace(t *testing.T) {
	repo := testutil.TempWorktreeWithBareOrigin(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `[{"id":1,"name":"app","path":"app","path_with_namespace":"g/app","default_branch":"master","http_url_to_repo":%[1]q,"ssh_url_to_repo":%[1]q}]`, repo.Origin)
	}))
	defer server.Close()
	forge := func(name string) string {
		return fmt.Sprintf("  %[1]s:\n    path: %[1]s\n    configLink: ./shared.yaml\n    source:\n      provider: gitlab\n      org: first\n      baseURL: %[2]s\n"+
			"    sync:\n      strategy: pull\n      cleanupOrphans: true\n", name, server.URL)
	}
	dev := originWithFiles(t, map[string]string{
		DefaultConfigFile: "workspaces:\n" + forge("kept") + forge("linked"),
		"shared.yaml":     "repositories: []\n",
		".gitignore":      "kept/\nlinked/\n",
	})
	root := writeNestedTree(t, map[string]string{".": "workspaces:\n" + gitWorkspace("dev", dev)})
	dir := filepath.Join(root, "dev")
	runGit(t, root, "clone", "-q", dev, dir)
	for _, name := range []string{"mine", "indirect", "orphan"} {
		runGit(t, root, "clone", "-q", repo.Origin, filepath.Join(dir, "kept", name))
	}
	own := "# mine\n" + listRepo("mine", "mine", repo.Origin, "") + "workspaces:\n  tools:\n    path: tools\n    type: config\n"
	writeStrategyConfig(t, filepath.Join(dir, "kept", "tools", DefaultConfigFile), listRepo("indirect", "../indirect", repo.Origin, ""))
	file := filepath.Join(dir, "kept", DefaultConfigFile)
	writeStrategyConfig(t, file, own)

	output, err := runSyncForExit(t, root, "--recurse-workspaces")
	if err != nil {
		t.Errorf("sync: %v\n%s", err, output)
	}
	if got, readErr := os.ReadFile(file); readErr != nil || string(got) != own {
		t.Errorf("config = %q, error = %v, want it unchanged", got, readErr)
	}
	if isLink, linkErr := config.IsConfigSymlink(filepath.Join(dir, "linked", DefaultConfigFile)); linkErr != nil || !isLink {
		t.Errorf("the other workspace is linked: %v, error = %v", isLink, linkErr)
	}
	for path, want := range map[string]bool{"kept/app": true, "linked/app": true, "kept/mine": true, "kept/indirect": true, "kept/orphan": false} {
		if _, statErr := os.Stat(filepath.Join(dir, filepath.FromSlash(path), ".git")); (statErr == nil) != want {
			t.Errorf("%s exists: %v, want %v", path, statErr == nil, want)
		}
	}
	if t.Failed() {
		t.Log(output)
	}
}

// The link of a root workspace may complete a cycle that no config shows before
// it. The sync then ends before a hook runs or a repository is cloned.
func TestSyncRefusesCycleThroughNewLink(t *testing.T) {
	repo := testutil.TempWorktreeWithBareOrigin(t)
	root := writeNestedTree(t, map[string]string{".": "workspaces:\n" +
		gitWorkspace("app", repo.Origin) + "    hooks:\n      before:\n        - touch hook-ran\n" +
		nestedEntry("kids", "    configLink: ./loop.yaml\n"+entryRecursive)})
	writeStrategyConfig(t, filepath.Join(root, "loop.yaml"), "workspaces:\n  back:\n    type: config\n    path: ../\n"+entryRecursive)

	output, err := runSyncForExit(t, root)
	if !errors.Is(err, config.ErrConfigCycle) {
		t.Errorf("sync error = %v, want a config cycle\n%s", err, output)
	}
	for _, name := range []string{"hook-ran", "app"} {
		if _, statErr := os.Stat(filepath.Join(root, name)); statErr == nil {
			t.Errorf("the sync created %s before it refused the config\n%s", name, output)
		}
	}
}

// Configs are linked or bootstrapped for the workspaces of the root only. One
// that is missing further down is reported, not created.
func TestNestedSyncWritesNoMissingConfig(t *testing.T) {
	for _, tc := range []struct{ name, entry string }{
		{name: "missing", entry: entryRecursive},
		{name: "link", entry: "    configLink: ./shared.yaml\n" + entryRecursive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeNestedTree(t, map[string]string{
				".":    "workspaces:\n" + nestedEntry("kids", entryRecursive),
				"kids": "workspaces:\n" + nestedEntry("sub", tc.entry),
			})
			writeStrategyConfig(t, filepath.Join(root, "kids", "shared.yaml"), "repositories: []\n")
			before := listTree(t, root)

			output, err := runSyncForExit(t, root)
			if reported := strings.Contains(output, "only the root config links configs"); reported != (tc.name == "link") {
				t.Errorf("output reports a skipped link: %v\n%s", reported, output)
			}
			if err == nil || !strings.Contains(err.Error(), "has no config") || !strings.Contains(err.Error(), filepath.Join("kids", "sub")) {
				t.Errorf("sync error = %v, want it to report kids/sub\n%s", err, output)
			}
			if after := listTree(t, root); !slices.Equal(after, before) {
				t.Errorf("sync changed the tree: %v, want %v", after, before)
			}
		})
	}
}

// Planning a nested git workspace must not replace the config its directory
// already holds, whatever the sync then does with the repository.
func TestNestedSyncKeepsConfigInPlaceOfLink(t *testing.T) {
	repo := testutil.TempWorktreeWithBareOrigin(t)
	linked := "workspaces:\n" + gitWorkspace("app", repo.Origin) + "    configLink: ./shared.yaml\n"
	two := "workspaces:\n" + nestedEntry("kids", entryRecursive) + nestedEntry("other", entryRecursive)
	for _, tc := range []struct {
		name    string
		dir     string // of the config with the link
		configs map[string]string
		wantErr bool
	}{
		{name: "child", dir: "kids", configs: map[string]string{
			".": "workspaces:\n" + nestedEntry("kids", entryRecursive), "kids": linked,
		}},
		{name: "grandchild", dir: "kids/sub", configs: map[string]string{
			".": "workspaces:\n" + nestedEntry("kids", entryRecursive), "kids": "workspaces:\n" + nestedEntry("sub", entryRecursive), "kids/sub": linked,
		}},
		{name: "read-only above", dir: "kids/sub", configs: map[string]string{
			".": "workspaces:\n" + nestedEntry("kids", entryReadOnly), "kids": "workspaces:\n" + nestedEntry("sub", entryRecursive), "kids/sub": linked,
		}},
		{name: "conflict", dir: "kids", wantErr: true, configs: map[string]string{
			".": two, "kids": linked, "other": listRepo("app", "../kids/app", "https://example.com/else.git", ""),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeNestedTree(t, tc.configs)
			dir := filepath.Join(root, filepath.FromSlash(tc.dir))
			writeStrategyConfig(t, filepath.Join(dir, "shared.yaml"), "repositories: []\n")
			runGit(t, root, "clone", "-q", repo.Origin, filepath.Join(dir, "app"))
			file := filepath.Join(dir, "app", DefaultConfigFile)
			const own = "# mine\nrepositories: []\n"
			writeStrategyConfig(t, file, own)

			output, err := runSyncForExit(t, root)
			if (err != nil) != tc.wantErr {
				t.Errorf("sync error = %v, want one: %v\n%s", err, tc.wantErr, output)
			}
			if isLink, linkErr := config.IsConfigSymlink(file); linkErr != nil || isLink {
				t.Errorf("config is a symlink: %v, error = %v\n%s", isLink, linkErr, output)
			}
			if got, readErr := os.ReadFile(file); readErr != nil || string(got) != own {
				t.Errorf("config = %q, error = %v, want it unchanged", got, readErr)
			}
			if !strings.Contains(output, "Not linking") {
				t.Errorf("output does not report the link:\n%s", output)
			}
		})
	}
}
