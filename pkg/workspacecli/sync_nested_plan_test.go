// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// nestedEntry is a workspaces entry for the config in directory name.
func nestedEntry(name, extra string) string {
	return fmt.Sprintf("  %s:\n    type: config\n    path: %s\n%s", name, name, extra)
}

const (
	entryRecursive = "    sync:\n      recursive: true\n"
	entryReadOnly  = "    access: read-only\n" + entryRecursive
	entryReset     = entryRecursive + "      strategy: reset\n"
)

// listRepo is a repositories list of one repository.
func listRepo(name, path, url, extra string) string {
	return fmt.Sprintf("repositories:\n  - name: %s\n    path: %s\n    url: %s\n%s", name, path, url, extra)
}

// planTree plans the configs of files, keyed by directory, below a new root.
func planTree(t *testing.T, files map[string]string, rootActions func(root string) []reposync.Action, override string, dryRun bool) (root string, plan configTreePlan, output string) {
	t.Helper()
	root = t.TempDir()
	for dir, body := range files {
		writeStrategyConfig(t, filepath.Join(root, filepath.FromSlash(dir), DefaultConfigFile), body)
	}
	cfg, err := config.LoadConfigLevel(root, DefaultConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.LoadWorkspaces(root, cfg, config.HybridMode); err != nil {
		t.Fatal(err)
	}
	nodes, err := config.WalkConfigs(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var actions []reposync.Action
	if rootActions != nil {
		actions = rootActions(root)
	}
	var out bytes.Buffer
	plan, err = configTreePlanner{out: &out, strategyStr: override, dryRun: dryRun, kept: new([]reposync.KeptDirectory)}.plan(context.Background(), nodes, actions)
	if err != nil {
		t.Fatalf("plan: %v\n%s", err, out.String())
	}
	return root, plan, out.String()
}

// describeActions renders actions as "workspace:name strategy", in order.
func describeActions(actions []reposync.Action) []string {
	got := make([]string, 0, len(actions))
	for _, action := range actions {
		line := action.Workspace + ":" + action.Repo.Name + " " + string(action.Strategy)
		if action.ReadOnly {
			line += " read-only"
		}
		got = append(got, line)
	}
	return got
}

const repoURL = "https://example.com/team/app.git"

// Every level is planned, nearest first, and a level takes the strategy that
// the level above settled on unless it declares its own.
func TestPlanConfigTreeStrategyReachesEveryLevel(t *testing.T) {
	repo := func(name string) string { return listRepo(name, name, repoURL, "") }
	chain := func(rootEntry, kidsTop, kidsEntry, subTop string) map[string]string {
		return map[string]string{
			"":         "workspaces:\n" + nestedEntry("kids", rootEntry),
			"kids":     kidsTop + repo("b") + "workspaces:\n" + nestedEntry("sub", kidsEntry),
			"kids/sub": subTop + repo("c") + "workspaces:\n  git:\n    type: git\n    path: d\n    url: " + repoURL + "\n",
		}
	}
	for _, tc := range []struct {
		name, override string
		files          map[string]string
		want           []string
	}{
		{
			name: "undeclared is pull", files: chain(entryRecursive, "", entryRecursive, ""),
			want: []string{"kids:b pull", "kids/sub:c pull", "kids/sub/git:git pull"},
		},
		{
			name: "top entry", files: chain(entryReset, "", entryRecursive, ""),
			want: []string{"kids:b reset", "kids/sub:c reset", "kids/sub/git:git reset"},
		},
		{
			name: "middle file over top entry", files: chain(entryReset, "strategy: fetch\n", entryRecursive, ""),
			want: []string{"kids:b fetch", "kids/sub:c fetch", "kids/sub/git:git fetch"},
		},
		{
			name: "middle entry over middle file", files: chain(entryRecursive, "strategy: fetch\n", entryReset, ""),
			want: []string{"kids:b fetch", "kids/sub:c reset", "kids/sub/git:git reset"},
		},
		{
			name: "own file over entries", files: chain(entryReset, "", entryReset, "strategy: skip\n"),
			want: []string{"kids:b reset", "kids/sub:c skip", "kids/sub/git:git skip"},
		},
		{
			name: "override", override: "rebase", files: chain(entryReset, "", entryRecursive, "strategy: skip\n"),
			want: []string{"kids:b rebase", "kids/sub:c rebase", "kids/sub/git:git rebase"},
		},
		{
			name: "read-only top entry binds all levels", override: "reset",
			files: chain(entryReadOnly, "", entryReset, "strategy: reset\n"),
			want:  []string{"kids:b pull read-only", "kids/sub:c pull read-only", "kids/sub/git:git pull read-only"},
		},
		{
			name: "recursive off below", files: chain(entryRecursive, "", "", ""),
			want: []string{"kids:b pull"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan, out := planTree(t, tc.files, nil, tc.override, true)
			if plan.err != nil {
				t.Errorf("plan error = %v\n%s", plan.err, out)
			}
			if got := describeActions(plan.actions); !slices.Equal(got, tc.want) {
				t.Errorf("actions = %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}

// A config that cannot be planned leaves its siblings planned, is an error, and
// keeps everything the run was going to delete.
func TestPlanConfigTreeKeepsSiblingsOfUnplannedConfig(t *testing.T) {
	files := func(bad string) map[string]string {
		entries := "workspaces:\n" + nestedEntry("bad", entryRecursive) + nestedEntry("good", entryRecursive)
		files := map[string]string{
			"":          "workspaces:\n" + nestedEntry("kids", entryRecursive),
			"kids":      entries,
			"kids/good": listRepo("app", "app", repoURL, ""),
		}
		if bad != "" {
			files["kids/bad"] = bad
		}
		return files
	}
	orphan := func(root string) []reposync.Action {
		return []reposync.Action{{Type: reposync.ActionDelete, Repo: reposync.RepoSpec{Name: "old", TargetPath: filepath.Join(root, "old")}}}
	}
	for _, tc := range []struct {
		name, bad string
		listed    bool // the config counts among those whose access is unknown
	}{
		{name: "missing"},
		{name: "malformed", bad: "repositories: [\n", listed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan, out := planTree(t, files(tc.bad), orphan, "", true)
			if tc.bad == "" {
				if want := []string{filepath.Join(root, "kids", "bad")}; plan.err != nil || !slices.Equal(plan.missing, want) {
					t.Errorf("missing = %q, error = %v, want %q and no error", plan.missing, plan.err, want)
				}
			} else if plan.err == nil || !strings.Contains(plan.err.Error(), "'kids/bad'") || len(plan.missing) != 0 {
				t.Errorf("missing = %q, error = %v, want none and an error that names kids/bad", plan.missing, plan.err)
			}
			if got, want := describeActions(plan.actions), []string{"kids/good:app pull"}; !slices.Equal(got, want) {
				t.Errorf("actions = %q, want %q\n%s", got, want, out)
			}
			bad := filepath.Join(root, "kids", "bad", DefaultConfigFile)
			if got := slices.Contains(plan.configs, bad); got != tc.listed {
				t.Errorf("configs %q list the bad config: %v, want %v", plan.configs, got, tc.listed)
			}
			if !strings.Contains(out, "nothing is deleted") {
				t.Errorf("output does not tell about the kept orphan:\n%s", out)
			}
		})
	}

	t.Run("nothing wrong", func(t *testing.T) {
		_, plan, out := planTree(t, files(listRepo("ok", "ok", repoURL, "")), orphan, "", true)
		if plan.err != nil {
			t.Fatalf("plan error = %v\n%s", plan.err, out)
		}
		if len(plan.actions) != 3 || plan.actions[0].Type != reposync.ActionDelete {
			t.Errorf("actions = %q, want the orphan first and two repositories", describeActions(plan.actions))
		}
	})
}

// A dry run does not count a child of the root as missing when the real run
// creates its config first. That is so for the root's own children only.
func TestPlanConfigTreeMissingConfigInDryRun(t *testing.T) {
	for _, tc := range []struct {
		name, mode  string
		dryRun      bool
		wantMissing bool
	}{
		{name: "dry run", dryRun: true},
		{name: "dry run without bootstrap", mode: "    childConfigMode: none\n", dryRun: true, wantMissing: true},
		{name: "real run", wantMissing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"": "workspaces:\n" + nestedEntry("kids", tc.mode+entryRecursive)}
			_, plan, out := planTree(t, files, nil, "", tc.dryRun)
			if plan.err != nil || (len(plan.missing) > 0) != tc.wantMissing {
				t.Errorf("missing = %q, error = %v, want one missing: %v and no error\n%s", plan.missing, plan.err, tc.wantMissing, out)
			}
		})
	}
}

// Who decides when more than one config lists a directory.
func TestPlanConfigTreeRepositoryListedTwice(t *testing.T) {
	shared := func(path, url, extra string) string { return listRepo("app", path, url, extra) }
	siblings := func(aEntry, a, b string) map[string]string {
		return map[string]string{
			"":  "workspaces:\n" + nestedEntry("a", aEntry) + nestedEntry("b", entryRecursive),
			"a": a, "b": b,
		}
	}
	const reset, branch = "    strategy: reset\n", "    branch: dev\n"
	for _, tc := range []struct {
		name     string
		files    map[string]string
		want     string // the first action for the directory, "" when it is left alone
		conflict bool
	}{
		{name: "same", files: siblings(entryRecursive, shared("../app", repoURL, ""), shared("../app", repoURL, "")), want: "a:app pull"},
		{name: "ssh and https", files: siblings(entryRecursive, shared("../app", repoURL, ""), shared("../app", "git@example.com:team/app.git", "")), want: "a:app pull"},
		{name: "other strategy", files: siblings(entryRecursive, shared("../app", repoURL, ""), shared("../app", repoURL, reset)), conflict: true},
		{name: "other url", files: siblings(entryRecursive, shared("../app", repoURL, ""), shared("../app", "https://example.com/other/app.git", "")), conflict: true},
		{name: "other branch", files: siblings(entryRecursive, shared("../app", repoURL, ""), shared("../app", repoURL, branch)), conflict: true},
		{name: "read-only settles the strategy", files: siblings(entryReadOnly, shared("../app", repoURL, ""), shared("../app", repoURL, reset)), want: "a:app pull read-only"},
		{name: "read-only does not settle the url", files: siblings(entryReadOnly, shared("../app", repoURL, ""), shared("../app", "https://example.com/other/app.git", "")), conflict: true},
		{
			name: "nearer wins", want: "a:app reset",
			files: map[string]string{
				"":    "workspaces:\n" + nestedEntry("a", entryRecursive),
				"a":   shared("../app", repoURL, reset) + "workspaces:\n" + nestedEntry("x", entryRecursive),
				"a/x": shared("../../app", repoURL, "    strategy: fetch\n"),
			},
		},
		{
			name: "farther read-only still binds", want: "a:app pull read-only",
			files: map[string]string{
				"":    "workspaces:\n" + nestedEntry("a", entryRecursive),
				"a":   shared("../app", repoURL, reset) + "workspaces:\n" + nestedEntry("x", entryReadOnly),
				"a/x": shared("../../app", repoURL, ""),
			},
		},
		{
			name: "farther does not stand in for a conflict", conflict: true,
			files: map[string]string{
				"":    "workspaces:\n" + nestedEntry("a", entryRecursive) + nestedEntry("b", entryRecursive),
				"a":   shared("../app", repoURL, reset) + "workspaces:\n" + nestedEntry("x", entryRecursive),
				"a/x": shared("../../app", repoURL, ""),
				"b":   shared("../app", repoURL, ""),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan, out := planTree(t, tc.files, nil, "", true)
			got := ""
			if len(plan.actions) > 0 {
				got = describeActions(plan.actions)[0]
			}
			if got != tc.want {
				t.Errorf("first action = %q, want %q\n%s", got, tc.want, out)
			}
			if (plan.err != nil) != tc.conflict {
				t.Fatalf("plan error = %v, want conflict %v", plan.err, tc.conflict)
			}
			if !tc.conflict {
				return
			}
			for _, dir := range []string{"a", "b"} {
				if path := filepath.Join(root, dir, DefaultConfigFile); !strings.Contains(plan.err.Error(), path) {
					t.Errorf("plan error %v does not name %s", plan.err, path)
				}
			}
		})
	}
}

// A nested config cannot plan a directory that holds a config above it.
func TestPlanConfigTreeKeepsOffEnclosingConfigs(t *testing.T) {
	for _, path := range []string{"../..", "..", "../../.."} {
		t.Run(path, func(t *testing.T) {
			_, plan, out := planTree(t, map[string]string{
				"":         "workspaces:\n" + nestedEntry("kids", entryRecursive),
				"kids":     "workspaces:\n" + nestedEntry("sub", entryRecursive),
				"kids/sub": listRepo("up", path, repoURL, "") + "workspaces:\n  git:\n    type: git\n    path: " + path + "\n    url: " + repoURL + "\n",
			}, nil, "", true)
			if len(plan.actions) != 0 {
				t.Errorf("actions = %q, want none\n%s", describeActions(plan.actions), out)
			}
			if got := strings.Count(out, "reaches an enclosing config directory"); got != 2 {
				t.Errorf("output warns %d times, want 2:\n%s", got, out)
			}
		})
	}
}

func TestPlanConfigTreeRejectsUnknownStrategy(t *testing.T) {
	_, err := configTreePlanner{out: new(bytes.Buffer), strategyStr: "sideways"}.plan(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("plan accepted an unknown strategy")
	}
}

func TestRemoteIdentity(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"https://example.com/team/app.git", "git@example.com:team/app.git", true},
		{"ssh://git@example.com:2224/team/app", "https://user:secret@EXAMPLE.com/team/app/", true},
		{"https://example.com/team/app", "https://example.com/Team/app", false},
		{"https://example.com/team/app", "https://example.org/team/app", false},
		{"/srv/git/app.git", "/srv/git/app", true},
		{"/srv/git/app.git", "/srv/git/other.git", false},
		{"./a:b", "a:b", false},
	} {
		if got := remoteIdentity(tc.a) == remoteIdentity(tc.b); got != tc.same {
			t.Errorf("%q and %q compare equal: %v, want %v", tc.a, tc.b, got, tc.same)
		}
	}
	if got := remoteIdentity("https://user:secret@example.com/team/app"); strings.Contains(got, "secret") {
		t.Errorf("identity %q holds a credential", got)
	}
}
