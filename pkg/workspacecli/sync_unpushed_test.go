// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// initDiscardRepo returns a repository on master whose origin/master and
// origin/HEAD point at its only commit. The refs are written directly because
// the preview reads them without contacting the remote.
func initDiscardRepo(t *testing.T) string {
	t.Helper()
	repo := initSyncParticipationRepo(t)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "--allow-empty", "-m", "base")
	setOriginRef(t, repo, "master")
	runGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")
	return repo
}

// setOriginRef makes origin/<branch> point to the current commit.
func setOriginRef(t *testing.T, repo, branch string) {
	t.Helper()
	runGit(t, repo, "update-ref", "refs/remotes/origin/"+branch, "HEAD")
}

func commitEmpty(t *testing.T, repo string, count int) {
	t.Helper()
	for i := range count {
		runGit(t, repo, "commit", "--allow-empty", "-m", fmt.Sprintf("local %d", i))
	}
}

// renderSyncPreviews returns what each of the two preview screens prints.
func renderSyncPreviews(t *testing.T, action reposync.Action) map[string]string {
	t.Helper()
	actions := []reposync.Action{action}

	var detailed, compact bytes.Buffer
	changes, summary := buildDetailedSyncPreview(t.Context(), actions)
	displayDetailedSyncPreview(&detailed, changes, summary)
	displayCompactSyncPreview(t.Context(), &compact, summary, actions)
	return map[string]string{"detailed": detailed.String(), "compact": compact.String()}
}

func discardAction(path, branch string, strategy reposync.Strategy) reposync.Action {
	return reposync.Action{
		Repo:     reposync.RepoSpec{Name: "api-server", TargetPath: path, Branch: branch},
		Type:     reposync.ActionUpdate,
		Strategy: strategy,
	}
}

func TestSyncPreviewsWarnAboutDiscardedCommits(t *testing.T) {
	const unchecked = "could not be checked for local commits"

	for _, tt := range []struct {
		name     string
		setup    func(t *testing.T, repo string)
		branch   string
		strategy reposync.Strategy
		want     string // empty means no warning about commits
	}{
		{
			name:     "reset ahead by one",
			setup:    func(t *testing.T, repo string) { t.Helper(); commitEmpty(t, repo, 1) },
			branch:   "master",
			strategy: reposync.StrategyReset,
			want:     "1 local commit not on origin/master will be discarded by reset",
		},
		{
			name:     "reset ahead by three",
			setup:    func(t *testing.T, repo string) { t.Helper(); commitEmpty(t, repo, 3) },
			branch:   "master",
			strategy: reposync.StrategyReset,
			want:     "3 local commits not on origin/master will be discarded by reset",
		},
		{
			name: "reset diverged counts only local commits",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				runGit(t, repo, "checkout", "-b", "upstream")
				commitEmpty(t, repo, 1)
				setOriginRef(t, repo, "master")
				runGit(t, repo, "checkout", "master")
				runGit(t, repo, "commit", "--allow-empty", "-m", "mine 1")
				runGit(t, repo, "commit", "--allow-empty", "-m", "mine 2")
			},
			branch:   "master",
			strategy: reposync.StrategyReset,
			want:     "2 local commits not on origin/master",
		},
		{
			name:     "reset equal to origin",
			setup:    func(*testing.T, string) {},
			branch:   "master",
			strategy: reposync.StrategyReset,
		},
		{
			name: "reset behind origin",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				commitEmpty(t, repo, 1)
				setOriginRef(t, repo, "master")
				runGit(t, repo, "reset", "--hard", "HEAD~1")
			},
			branch:   "master",
			strategy: reposync.StrategyReset,
		},
		{
			name: "reset counts the configured branch, not the current one",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				commitEmpty(t, repo, 2)
				runGit(t, repo, "checkout", "-b", "feature")
				commitEmpty(t, repo, 3)
			},
			branch:   "master",
			strategy: reposync.StrategyReset,
			want:     "2 local commits not on origin/master",
		},
		{
			name: "reset ignores a current branch it only switches away from",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				runGit(t, repo, "checkout", "-b", "feature")
				commitEmpty(t, repo, 3)
			},
			branch:   "master",
			strategy: reposync.StrategyReset,
		},
		{
			name:     "reset without a configured branch compares with origin/HEAD",
			setup:    func(t *testing.T, repo string) { t.Helper(); commitEmpty(t, repo, 2) },
			strategy: reposync.StrategyReset,
			want:     "2 local commits not on origin/HEAD",
		},
		{
			name:     "reset takes the first listed branch that origin has",
			setup:    func(t *testing.T, repo string) { t.Helper(); commitEmpty(t, repo, 2) },
			branch:   "develop, master",
			strategy: reposync.StrategyReset,
			want:     "2 local commits not on origin/master",
		},
		{
			name: "reset to a branch that exists only on origin",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				setOriginRef(t, repo, "develop")
				commitEmpty(t, repo, 2)
			},
			branch:   "develop,master",
			strategy: reposync.StrategyReset,
		},
		{
			name: "reset to a branch that was never fetched",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				runGit(t, repo, "branch", "develop")
			},
			branch:   "develop",
			strategy: reposync.StrategyReset,
			want:     unchecked,
		},
		{
			name: "reset without origin/HEAD",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				runGit(t, repo, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
			},
			strategy: reposync.StrategyReset,
			want:     unchecked,
		},
		{
			name:     "reclone ahead",
			setup:    func(t *testing.T, repo string) { t.Helper(); commitEmpty(t, repo, 2) },
			branch:   "master",
			strategy: reposync.StrategyReclone,
			want:     "2 local commits not on any origin branch will be discarded by reclone",
		},
		{
			name:     "former name of reclone",
			setup:    func(t *testing.T, repo string) { t.Helper(); commitEmpty(t, repo, 2) },
			branch:   "master",
			strategy: reposync.Strategy("clone"),
			want:     "2 local commits not on any origin branch will be discarded by reclone",
		},
		{
			name: "reclone counts branches that are not checked out",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				runGit(t, repo, "checkout", "-b", "feature")
				commitEmpty(t, repo, 2)
				runGit(t, repo, "checkout", "master")
			},
			branch:   "master",
			strategy: reposync.StrategyReclone,
			want:     "2 local commits not on any origin branch",
		},
		{
			name: "reclone with every commit on some origin branch",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				commitEmpty(t, repo, 2)
				setOriginRef(t, repo, "feature")
			},
			branch:   "master",
			strategy: reposync.StrategyReclone,
		},
		{
			name: "reclone without fetched branches",
			setup: func(t *testing.T, repo string) {
				t.Helper()
				runGit(t, repo, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
				runGit(t, repo, "update-ref", "-d", "refs/remotes/origin/master")
			},
			strategy: reposync.StrategyReclone,
			want:     unchecked,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := initDiscardRepo(t)
			tt.setup(t, repo)

			for screen, output := range renderSyncPreviews(t, discardAction(repo, tt.branch, tt.strategy)) {
				if tt.want != "" {
					if !strings.Contains(output, tt.want) {
						t.Errorf("%s preview lacks %q, got:\n%s", screen, tt.want, output)
					}
					continue
				}
				assertNoCommitWarning(t, screen, output)
			}
		})
	}
}

func assertNoCommitWarning(t *testing.T, screen, output string) {
	t.Helper()
	for _, phrase := range []string{"will be discarded", "local commits that"} {
		if strings.Contains(output, phrase) {
			t.Errorf("%s preview must not warn about commits, got:\n%s", screen, output)
		}
	}
}

func TestSyncPreviewsOmitCommitWarningForKeepingStrategies(t *testing.T) {
	repo := initDiscardRepo(t)
	commitEmpty(t, repo, 2)

	for _, strategy := range []reposync.Strategy{
		reposync.StrategyPull, reposync.StrategyFetch, reposync.StrategyRebase, reposync.StrategySkip,
	} {
		t.Run(string(strategy), func(t *testing.T) {
			for screen, output := range renderSyncPreviews(t, discardAction(repo, "master", strategy)) {
				assertNoCommitWarning(t, screen, output)
			}
		})
	}
}

func TestSyncPreviewsShowDirtyAndCommitWarningsTogether(t *testing.T) {
	repo := initDiscardRepo(t)
	commitEmpty(t, repo, 2)
	if err := os.WriteFile(filepath.Join(repo, "README"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dirty := map[string]string{
		"detailed": "Local uncommitted changes may be overwritten",
		"compact":  "has local changes (may be overwritten)",
	}
	for screen, output := range renderSyncPreviews(t, discardAction(repo, "master", reposync.StrategyReset)) {
		for _, want := range []string{dirty[screen], "2 local commits not on origin/master"} {
			if !strings.Contains(output, want) {
				t.Errorf("%s preview lacks %q, got:\n%s", screen, want, output)
			}
		}
	}
}

// A target that is not a repository itself must not be judged by the
// repository that happens to contain it.
func TestSyncPreviewsIgnoreEnclosingRepository(t *testing.T) {
	parent := initDiscardRepo(t)
	commitEmpty(t, parent, 2)
	plain := filepath.Join(parent, "plain")
	if err := os.Mkdir(plain, 0o750); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{
		"plain directory": plain,
		"missing target":  filepath.Join(parent, "missing"),
	} {
		for _, strategy := range []reposync.Strategy{reposync.StrategyReset, reposync.StrategyReclone} {
			t.Run(name+"/"+string(strategy), func(t *testing.T) {
				for screen, output := range renderSyncPreviews(t, discardAction(path, "master", strategy)) {
					assertNoCommitWarning(t, screen, output)
				}
			})
		}
	}
}

// A repository that --recurse-workspaces finds is in no preview. The warning
// comes before its config runs, and only when the strategy discards commits.
func TestRunChildSyncWarnsAboutDiscardedCommits(t *testing.T) {
	const warning = "app: 1 local commit not on "
	for _, tc := range []struct {
		strategy string
		readOnly bool
		warns    bool
	}{
		{strategy: "reset", warns: true},
		{strategy: "reclone", warns: true},
		{strategy: "pull"},
		{strategy: "reset", readOnly: true},
	} {
		t.Run(fmt.Sprintf("%s, readOnly=%v", tc.strategy, tc.readOnly), func(t *testing.T) {
			work := localWorkFixture(t)
			child := t.TempDir()
			writeStrategyConfig(t, filepath.Join(child, DefaultConfigFile), work.repositories(tc.strategy))

			var out bytes.Buffer
			runChildSync(t.Context(), child, recursiveSyncOpts{
				MaxDepth: 1,
				Visited:  map[string]bool{},
				Out:      &out,
				ReadOnly: tc.readOnly,
				Parallel: 1,
			})
			if kept := work.kept(t); kept == tc.warns {
				t.Errorf("local work kept = %v\n%s", kept, out.String())
			}
			if !tc.warns {
				assertNoCommitWarning(t, "child sync", out.String())
			} else if !strings.Contains(out.String(), warning) {
				t.Errorf("output lacks %q:\n%s", warning, out.String())
			}
		})
	}
}

// The warning only informs: the dry run keeps the commits, the sync still
// discards them, and both succeed.
func TestSyncWarnsAboutDiscardedCommitsAndStillRuns(t *testing.T) {
	const warning = "2 local commits not on origin/master will be discarded by reset"
	origin := initSyncParticipationRepo(t)
	runGit(t, origin, "add", "-A")
	runGit(t, origin, "commit", "--allow-empty", "-m", "base")
	root := t.TempDir()
	repo := filepath.Join(root, "api-server")
	runGit(t, root, "clone", "-q", origin, repo)
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "user.name", "Test")
	commitEmpty(t, repo, 2)
	writeSyncKindConfig(t, root, fmt.Sprintf(
		"strategy: reset\nworkspaces:\n  api-server:\n    path: api-server\n    url: %q\n    branch: master\n", origin))

	for _, tt := range []struct {
		name  string
		args  []string
		ahead string // commits left on master afterwards
	}{
		{name: "dry run", args: []string{"--dry-run"}, ahead: "2"},
		{name: "sync", ahead: "0"},
	} {
		output, err := runSyncForExit(t, root, tt.args...)
		if err != nil {
			t.Errorf("%s: %v\n%s", tt.name, err, output)
		}
		if !strings.Contains(output, warning) {
			t.Errorf("%s lacks %q, got:\n%s", tt.name, warning, output)
		}
		ahead, err := gitOutputE(repo, "rev-list", "--count", "origin/master..master")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(ahead); got != tt.ahead {
			t.Errorf("%s left %s local commits, want %s\n%s", tt.name, got, tt.ahead, output)
		}
	}
}
