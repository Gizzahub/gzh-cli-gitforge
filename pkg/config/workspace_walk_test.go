// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// walkEntry is a workspace entry that sync descends into.
func walkEntry(name, path, extra string) string {
	return fmt.Sprintf("  %s:\n    path: %s\n    type: config\n%s    sync:\n      recursive: true\n", name, path, extra)
}

func walkFrom(t *testing.T, root string) ([]*ConfigNode, error) {
	t.Helper()
	cfg, err := LoadConfigLevel(root, ".gz-git.yaml")
	if err != nil {
		t.Fatalf("root config: %v", err)
	}
	return WalkConfigs(root, cfg)
}

func walkLabels(nodes []*ConfigNode) []string {
	labels := make([]string, 0, len(nodes))
	for _, node := range nodes {
		labels = append(labels, node.Label)
	}
	return labels
}

func TestWalkConfigsNearestFirstByName(t *testing.T) {
	root := t.TempDir()
	writeWorkspaceConfig(t, root, "workspaces:\n"+walkEntry("z", "z", "")+walkEntry("a", "a", "    access: read-only\n")+
		"  off:\n    type: config\n    path: off\n")
	writeWorkspaceConfig(t, filepath.Join(root, "a"), "workspaces:\n"+walkEntry("deep", "deep", ""))
	writeWorkspaceConfig(t, filepath.Join(root, "a", "deep"), "strategy: fetch\n")
	writeWorkspaceConfig(t, filepath.Join(root, "z"), "workspaces:\n"+walkEntry("deep", "deep", ""))
	writeWorkspaceConfig(t, filepath.Join(root, "z", "deep"), "strategy: fetch\n")
	writeWorkspaceConfig(t, filepath.Join(root, "off"), "workspaces:\n"+walkEntry("deep", "deep", ""))

	nodes, err := walkFrom(t, root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"", "a", "z", "a/deep", "z/deep"}
	if got := walkLabels(nodes); !slices.Equal(got, want) {
		t.Fatalf("walked %q, want %q", got, want)
	}
	for _, node := range nodes {
		if node.Err != nil || node.Config == nil {
			t.Errorf("%q: config %v, err %v", node.Label, node.Config, node.Err)
		}
		if want := node.Label == "a" || node.Label == "a/deep"; node.ReadOnly != want {
			t.Errorf("%q: ReadOnly = %v, want %v", node.Label, node.ReadOnly, want)
		}
	}
	deep := nodes[3]
	if want := []string{root, filepath.Join(root, "a")}; deep.Depth() != 2 || !slices.Equal(deep.Enclosing(), want) {
		t.Errorf("a/deep: depth %d, enclosing %q, want 2, %q", deep.Depth(), deep.Enclosing(), want)
	}
}

// One config that is missing or broken must not hide its siblings, nor what
// was found next to it.
func TestWalkConfigsKeepsSiblingsOfBrokenConfig(t *testing.T) {
	root := t.TempDir()
	writeWorkspaceConfig(t, root, "workspaces:\n"+walkEntry("kids", "kids", ""))
	kids := filepath.Join(root, "kids")
	writeWorkspaceConfig(t, kids, "workspaces:\n"+walkEntry("absent", "absent", "")+walkEntry("broken", "broken", "")+
		walkEntry("conflict", "conflict", "")+walkEntry("good", "good", "")+walkEntry("orphan", "orphan", ""))
	writeWorkspaceConfig(t, filepath.Join(kids, "broken"), "workspaces: [\n")
	writeWorkspaceConfig(t, filepath.Join(kids, "conflict"),
		"workspaces:\n  bad:\n    type: git\n    path: bad\n    source:\n      provider: github\n      org: example\n")
	writeWorkspaceConfig(t, filepath.Join(kids, "good"), "strategy: fetch\n")
	writeWorkspaceConfig(t, filepath.Join(kids, "orphan"), "parent: ./nowhere.yaml\n")

	nodes, err := walkFrom(t, root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"", "kids", "kids/absent", "kids/broken", "kids/conflict", "kids/good", "kids/orphan"}
	if got := walkLabels(nodes); !slices.Equal(got, want) {
		t.Fatalf("walked %q, want %q", got, want)
	}
	for _, node := range nodes {
		failed := slices.Contains([]string{"kids/absent", "kids/broken", "kids/conflict", "kids/orphan"}, node.Label)
		if (node.Err != nil) != failed {
			t.Errorf("%q: err = %v, want failure %v", node.Label, node.Err, failed)
		}
		if absent := node.Label == "kids/absent"; errors.Is(node.Err, ErrNoChildConfig) != absent {
			t.Errorf("%q: err = %v, want ErrNoChildConfig %v", node.Label, node.Err, absent)
		}
		if conflict := node.Label == "kids/conflict"; errors.Is(node.Err, ErrWorkspaceTypeConflict) != conflict {
			t.Errorf("%q: err = %v, want ErrWorkspaceTypeConflict %v", node.Label, node.Err, conflict)
		}
	}
}

func TestWalkConfigsReadsYmlWithoutYaml(t *testing.T) {
	root := t.TempDir()
	writeWorkspaceConfig(t, root, "workspaces:\n"+walkEntry("both", "both", "")+walkEntry("yml", "yml", ""))
	writeWorkspaceConfig(t, filepath.Join(root, "both"), "strategy: fetch\n")
	for _, dir := range []string{"both", "yml"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, ".gz-git.yml"), []byte("strategy: rebase\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	nodes, err := walkFrom(t, root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"both": ".gz-git.yaml", "yml": ".gz-git.yml"}
	for _, node := range nodes[1:] {
		if node.Err != nil {
			t.Fatalf("%q: %v", node.Label, node.Err)
		}
		if got := filepath.Base(node.Config.ConfigPath); got != want[node.Label] {
			t.Errorf("%q: read %q, want %q", node.Label, got, want[node.Label])
		}
	}
}

func TestWalkConfigsRefusesTree(t *testing.T) {
	nest := func(levels int) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			t.Helper()
			dir := root
			for range levels {
				writeWorkspaceConfig(t, dir, "workspaces:\n"+walkEntry("n", "n", ""))
				dir = filepath.Join(dir, "n")
			}
			writeWorkspaceConfig(t, dir, "strategy: fetch\n")
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, string)
		want  error
	}{
		{name: "own directory", want: ErrConfigCycle, setup: func(t *testing.T, root string) {
			t.Helper()
			writeWorkspaceConfig(t, root, "workspaces:\n"+walkEntry("self", ".", ""))
		}},
		{name: "back to the root", want: ErrConfigCycle, setup: func(t *testing.T, root string) {
			t.Helper()
			writeWorkspaceConfig(t, root, "workspaces:\n"+walkEntry("a", "a", ""))
			writeWorkspaceConfig(t, filepath.Join(root, "a"), "workspaces:\n"+walkEntry("up", "..", ""))
		}},
		{name: "symlink to the root", want: ErrConfigCycle, setup: func(t *testing.T, root string) {
			t.Helper()
			writeWorkspaceConfig(t, root, "workspaces:\n"+walkEntry("a", "a", ""))
			writeWorkspaceConfig(t, filepath.Join(root, "a"), "workspaces:\n"+walkEntry("link", "link", ""))
			if err := os.Symlink(root, filepath.Join(root, "a", "link")); err != nil {
				t.Skipf("symlink: %v", err)
			}
		}},
		{name: "deepest allowed", setup: nest(MaxConfigDepth)},
		{name: "too deep", setup: nest(MaxConfigDepth + 1), want: ErrConfigDepth},
		{name: "siblings sharing a config", setup: func(t *testing.T, root string) {
			t.Helper()
			writeWorkspaceConfig(t, root, "workspaces:\n"+walkEntry("one", "shared", "")+walkEntry("two", "shared", ""))
			writeWorkspaceConfig(t, filepath.Join(root, "shared"), "strategy: fetch\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			nodes, err := walkFrom(t, root)
			if tc.want == nil {
				if err != nil {
					t.Fatal(err)
				}
				if last := nodes[len(nodes)-1]; last.Err != nil {
					t.Fatalf("%q: %v", last.Label, last.Err)
				}
				return
			}
			if !errors.Is(err, tc.want) || nodes != nil {
				t.Fatalf("walk = %d configs, err %v, want none and %v", len(nodes), err, tc.want)
			}
		})
	}
}
