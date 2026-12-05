package contextref

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil/builders"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

const sampleManifest = "schema: gz-git.context-reference/v1\ncontext:\n  entrypoints:\n    - path: README.md\n"

func TestObserveFourStateMatrix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(*testing.T, *builders.GitRepoBuilder) string
		reason  string
		tracked bool
		present bool
	}{
		{
			name: "untracked absent",
			setup: func(t *testing.T, b *builders.GitRepoBuilder) string {
				t.Helper()
				return b.WithFile("README.md", "hi\n").Build()
			},
			reason: ReasonNotDeclared,
		},
		{
			name: "untracked present",
			setup: func(t *testing.T, b *builders.GitRepoBuilder) string {
				t.Helper()
				dir := b.WithFile("README.md", "hi\n").Build()
				writeFile(t, filepath.Join(dir, ManifestFile), sampleManifest)
				return dir
			},
			reason:  ReasonUntracked,
			present: true,
		},
		{
			name: "tracked absent",
			setup: func(t *testing.T, b *builders.GitRepoBuilder) string {
				t.Helper()
				dir := b.WithFile("README.md", "hi\n").WithFile(ManifestFile, sampleManifest).Build()
				if err := os.Remove(filepath.Join(dir, ManifestFile)); err != nil {
					t.Fatal(err)
				}
				return dir
			},
			reason:  ReasonMissingFile,
			tracked: true,
		},
		{
			name: "tracked present",
			setup: func(t *testing.T, b *builders.GitRepoBuilder) string {
				t.Helper()
				return b.WithFile("README.md", "hi\n").WithFile(ManifestFile, sampleManifest).Build()
			},
			tracked: true,
			present: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := tt.setup(t, builders.NewGitRepoBuilder(t))
			obs, err := Observe(context.Background(), Options{Dir: dir})
			if err != nil {
				t.Fatal(err)
			}
			if obs.Context.ComponentOutcome != OutcomeObserved {
				t.Fatalf("outcome = %s, want observed", obs.Context.ComponentOutcome)
			}
			if obs.Context.Reason != tt.reason {
				t.Fatalf("reason = %q, want %q", obs.Context.Reason, tt.reason)
			}
			if strings.Contains(obs.Context.Reason, "native-discovery") {
				t.Fatal("absence must not be native-discovery")
			}
			if obs.Context.Manifest == nil {
				t.Fatal("manifest state missing")
			}
			if obs.Context.Manifest.Tracked != tt.tracked || obs.Context.Manifest.Present != tt.present {
				t.Fatalf("tracked/present = %v/%v, want %v/%v",
					obs.Context.Manifest.Tracked, obs.Context.Manifest.Present, tt.tracked, tt.present)
			}
			if obs.ExitCode != cliutil.ExitOK {
				t.Fatalf("exit = %d, want 0", obs.ExitCode)
			}
			if obs.Schema != ObservationSchema {
				t.Fatalf("schema = %s, want %s", obs.Schema, ObservationSchema)
			}
		})
	}
}

func TestObserveIgnoresNonRootManifest(t *testing.T) {
	t.Parallel()
	dir := builders.NewGitRepoBuilder(t).WithFile("README.md", "hi\n").Build()
	nested := filepath.Join(dir, "nested", ManifestFile)
	if err := os.MkdirAll(filepath.Dir(nested), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, nested, sampleManifest)
	obs, err := Observe(context.Background(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Context.Reason != ReasonNotDeclared {
		t.Fatalf("reason = %q, want %s", obs.Context.Reason, ReasonNotDeclared)
	}
}

func TestObserveDoesNotMutateRepo(t *testing.T) {
	t.Parallel()
	dir := builders.NewGitRepoBuilder(t).
		WithFile("README.md", "hi\n").
		WithFile(ManifestFile, sampleManifest).
		Build()
	before := snapshotRepo(t, dir)
	if _, err := Observe(context.Background(), Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	after := snapshotRepo(t, dir)
	if before != after {
		t.Fatalf("repository mutated\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestObserveEntrypointDirtyAndIndexOnly(t *testing.T) {
	t.Parallel()
	dir := builders.NewGitRepoBuilder(t).
		WithFile("README.md", "hi\n").
		WithFile("keep.md", "keep\n").
		WithFile(ManifestFile, "schema: gz-git.context-reference/v1\ncontext:\n  entrypoints:\n    - path: README.md\n    - path: keep.md\n").
		Build()
	writeFile(t, filepath.Join(dir, "README.md"), "dirty\n")
	if err := os.Remove(filepath.Join(dir, "keep.md")); err != nil {
		t.Fatal(err)
	}
	obs, err := Observe(context.Background(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(obs.Context.Entrypoints) != 2 {
		t.Fatalf("entrypoints = %d", len(obs.Context.Entrypoints))
	}
	byPath := map[string]Entrypoint{}
	for _, ep := range obs.Context.Entrypoints {
		byPath[ep.Path] = ep
	}
	if !byPath["README.md"].Dirty || byPath["README.md"].Reason != ReasonDirty {
		t.Fatalf("README.md = %+v", byPath["README.md"])
	}
	if !byPath["keep.md"].IndexOnly || byPath["keep.md"].Reason != ReasonIndexOnly {
		t.Fatalf("keep.md = %+v", byPath["keep.md"])
	}
}

func TestObserveLiteralPathspecNotGlob(t *testing.T) {
	t.Parallel()
	dir := builders.NewGitRepoBuilder(t).
		WithFile("a.md", "plain\n").
		WithFile("[a].md", "bracket\n").
		WithFile(ManifestFile, "schema: gz-git.context-reference/v1\ncontext:\n  entrypoints:\n    - path: \"[a].md\"\n").
		Build()
	obs, err := Observe(context.Background(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(obs.Context.Entrypoints) != 1 || obs.Context.Entrypoints[0].Path != "[a].md" {
		t.Fatalf("entrypoints = %+v", obs.Context.Entrypoints)
	}
	ep := obs.Context.Entrypoints[0]
	if ep.Reason != "" || ep.WorktreeDigest == "" {
		t.Fatalf("entrypoint = %+v", ep)
	}
	want := contentDigest([]byte("bracket\n"))
	if ep.WorktreeDigest != want {
		t.Fatalf("digest = %s, want %s (must not hash a.md)", ep.WorktreeDigest, want)
	}
}

func TestObserveRejectsWorktreeSymlinkWithoutFollow(t *testing.T) {
	t.Parallel()
	dir := builders.NewGitRepoBuilder(t).
		WithFile("README.md", "secret-target\n").
		WithFile("keep.md", "keep\n").
		WithFile(ManifestFile, "schema: gz-git.context-reference/v1\ncontext:\n  entrypoints:\n    - path: README.md\n    - path: docs/SOUL.md\n").
		Build()
	if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("keep.md", filepath.Join(dir, "README.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	docs := filepath.Join(dir, "docs")
	if err := os.Mkdir(docs, 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(docs, "SOUL.md"), "soul\n")
	runGit(t, dir, "add", "docs/SOUL.md")
	runGit(t, dir, "commit", "-m", "add soul")
	if err := os.RemoveAll(docs); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", docs); err != nil {
		t.Fatal(err)
	}
	obs, err := Observe(context.Background(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]Entrypoint{}
	for _, ep := range obs.Context.Entrypoints {
		byPath[ep.Path] = ep
	}
	if byPath["README.md"].Reason != ReasonSymlink || byPath["README.md"].WorktreeDigest != "" {
		t.Fatalf("README.md = %+v", byPath["README.md"])
	}
	if byPath["docs/SOUL.md"].Reason != ReasonSymlink || byPath["docs/SOUL.md"].WorktreeDigest != "" {
		t.Fatalf("docs/SOUL.md = %+v", byPath["docs/SOUL.md"])
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func snapshotRepo(t *testing.T, dir string) string {
	t.Helper()
	cmds := [][]string{
		{"status", "--porcelain=v1"},
		{"diff-index", "HEAD"},
		{"ls-files", "-s"},
		{"config", "--local", "--list"},
	}
	var b strings.Builder
	for _, args := range cmds {
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		b.WriteString(strings.Join(args, " "))
		b.WriteByte('\n')
		b.Write(out)
	}
	walkErr := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if strings.HasPrefix(rel, ".git"+string(filepath.Separator)) || rel == ".git" {
			return nil
		}
		b.WriteString(rel)
		b.WriteByte(' ')
		b.WriteString(info.Mode().String())
		b.WriteByte('\n')
		return nil
	})
	if walkErr != nil {
		t.Fatal(walkErr)
	}
	return b.String()
}
