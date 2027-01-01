package reposync

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// The cleanup root and a target path may spell the same directory differently.
// That must not turn an expected repository, or a directory leading to it, into
// an orphan, and the real orphan must still be found.
func TestFSPlanner_OrphanCleanupMixedPathSpelling(t *testing.T) {
	base := t.TempDir()
	mkLocalRepos(t, base, []string{"repos/top", "repos/team/repo", "repos/store/inner", "repos/gone"})
	mkSymlink(t, "repos", filepath.Join(base, "link"))
	mkSymlink(t, "store", filepath.Join(base, "repos", ".alias"))
	t.Chdir(base)
	// The working directory may resolve symlinks that TempDir does not.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	absolute := filepath.Join(cwd, "repos")
	linked := filepath.Join(cwd, "link")

	tests := []struct {
		name, root, targets string
	}{
		{"same spelling", absolute, absolute},
		{"relative root, absolute targets", "repos", absolute},
		{"absolute root, relative targets", absolute, "repos"},
		{"uncleaned relative root", "./repos/", absolute},
		{"linked root, real targets", linked, absolute},
		{"real root, linked targets", absolute, linked},
		{"relative linked root, absolute targets", "link", absolute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := fsPlanDeletes(t, tt.root, []string{
				filepath.Join(tt.targets, "top"),
				filepath.Join(tt.targets, "team", "repo"),
				// Reaches "store" only through a link inside the root.
				filepath.Join(tt.targets, ".alias", "inner"),
			})
			if want := []string{filepath.Join(tt.root, "gone")}; !slices.Equal(got, want) {
				t.Errorf("deletes = %v, want %v", got, want)
			}
		})
	}
}

// The parent of a repository that is not cloned yet is still needed.
func TestFSPlanner_OrphanCleanupKeepsParentOfMissingRepo(t *testing.T) {
	base := t.TempDir()
	mkLocalRepos(t, base, []string{"repos/team/other", "repos/gone"})
	t.Chdir(base)

	got := fsPlanDeletes(t, "repos", []string{filepath.Join(base, "repos", "team", "new")})
	if want := []string{filepath.Join("repos", "gone")}; !slices.Equal(got, want) {
		t.Errorf("deletes = %v, want %v", got, want)
	}
}

// Cleaning "link/../repos" names another directory than the system opens, so
// such a path may neither be cleaned up nor tell what to keep.
func TestFSPlanner_OrphanCleanupRefusesLinkParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows drops link/.. before it follows the link")
	}
	base := t.TempDir()
	mkLocalRepos(t, base, []string{"repos/top", "other/ws", "other/repos/top"})
	mkSymlink(t, filepath.Join("other", "ws"), filepath.Join(base, "link"))

	repos := filepath.Join(base, "repos")
	otherRepos := filepath.Join(base, "other", "repos")
	tests := []struct {
		name, root, target string
	}{
		{"root", base + "/link/../repos", filepath.Join(repos, "top")},
		{"target", otherRepos, base + "/link/../repos/top"},
		{"missing target", otherRepos, base + "/link/../repos/missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsPlanMustFail(t, tt.root, tt.target)
		})
	}
}

// A ".." that does not follow a link is clear and must keep working.
func TestFSPlanner_OrphanCleanupAcceptsPlainParent(t *testing.T) {
	base := t.TempDir()
	mkLocalRepos(t, base, []string{"repos/top", "repos/gone", "ws"})

	root := base + filepath.FromSlash("/ws/../repos")
	got := fsPlanDeletes(t, root, []string{base + filepath.FromSlash("/ws/../repos/top")})
	if want := []string{filepath.Join(base, "repos", "gone")}; !slices.Equal(got, want) {
		t.Errorf("deletes = %v, want %v", got, want)
	}
}

// One unclear root stops the cleanup of the roots before it as well.
func TestFSPlanner_OrphanCleanupChecksAllRootsFirst(t *testing.T) {
	root := t.TempDir()
	mkLocalRepos(t, root, []string{"repo", "gone"})

	repos := []RepoSpec{{Name: "repo", TargetPath: filepath.Join(root, "repo")}}
	orphans, err := findOrphans(context.Background(), []string{root, ""}, repos)
	if err == nil || len(orphans.Actions) != 0 {
		t.Errorf("findOrphans() = %v, %v, want no actions and an error", orphans, err)
	}
}

// A path that does not say which directory is meant must not plan anything, even
// though the working directory has directories that could be taken for orphans.
func TestFSPlanner_OrphanCleanupRefusesUnclearPath(t *testing.T) {
	work, root := t.TempDir(), t.TempDir()
	mkLocalRepos(t, work, []string{"project"})
	mkLocalRepos(t, root, []string{"repo"})
	t.Chdir(work)

	repo := filepath.Join(root, "repo")
	tests := []struct {
		name, root, target string
	}{
		{"home target", root, "~/repos/repo"},
		{"home target of a named user", root, "~alice/repos/repo"},
		{"empty target", root, ""},
		{"home root", "~/repos", repo},
		{"bare home root", "~", repo},
		{"home root of a named user", "~alice/repos", repo},
		{"empty root", "", repo},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsPlanMustFail(t, tt.root, tt.target)
		})
	}
}

// A root that cannot be read is skipped, also when cleaning it would name the
// working directory.
func TestFSPlanner_OrphanCleanupSkipsMissingRoot(t *testing.T) {
	work, root := t.TempDir(), t.TempDir()
	mkLocalRepos(t, work, []string{"project"})
	mkLocalRepos(t, root, []string{"repo"})
	t.Chdir(work)

	missing := "missing/.."
	if runtime.GOOS == "windows" {
		missing = "missing"
	}
	if got := fsPlanDeletes(t, missing, []string{filepath.Join(root, "repo")}); len(got) != 0 {
		t.Errorf("deletes = %v, want none", got)
	}
}

func TestFSPlanner_OrphanCleanupStopsOnLinkLoop(t *testing.T) {
	root := t.TempDir()
	mkLocalRepos(t, root, []string{"repo"})
	mkSymlink(t, "loop", filepath.Join(root, "loop"))

	fsPlanMustFail(t, root, filepath.Join(root, "loop", "repo"))
}

// fsPlanMustFail checks that Plan returns an error and no action.
func fsPlanMustFail(t *testing.T, root, target string) {
	t.Helper()
	plan, err := FSPlanner{}.Plan(context.Background(), fsCleanupRequest(root, []string{target}))
	if err == nil {
		t.Error("Plan() error = nil, want an error")
	}
	if len(plan.Actions) != 0 {
		t.Errorf("actions = %v, want none", plan.Actions)
	}
}

func fsCleanupRequest(root string, targets []string) PlanRequest {
	repos := make([]RepoSpec, 0, len(targets))
	for _, target := range targets {
		repos = append(repos, RepoSpec{Name: filepath.Base(target), TargetPath: target})
	}
	return PlanRequest{
		Input:   PlanInput{Repos: repos},
		Options: PlanOptions{CleanupOrphans: true, Roots: []string{root}},
	}
}

// fsPlanDeletes returns the paths Plan would delete, in directory order.
func fsPlanDeletes(t *testing.T, root string, targets []string) []string {
	t.Helper()
	plan, err := FSPlanner{}.Plan(context.Background(), fsCleanupRequest(root, targets))
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	deletes := []string{}
	for _, action := range plan.Actions {
		if action.Type == ActionDelete {
			deletes = append(deletes, action.Repo.TargetPath)
		}
	}
	return deletes
}
