// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A directory stays when a config declares it, also one that only a config
// workspace leads to. Every config is keyed by its directory below the root,
// and org/old is the directory to remove.
func TestWorkspaceRemovalVetoFollowsConfigWorkspaces(t *testing.T) {
	const (
		tools    = "workspaces:\n  tools:\n    path: tools\n    type: config\n"
		declares = "repositories:\n  - path: ../old\n    url: https://example.invalid/old.git\n"
		declared = "a config declares a workspace there"
	)
	for _, tc := range []struct {
		name    string
		files   map[string]string
		links   map[string]string // config links: directory of the link to that of its target
		dirs    map[string]string // linked directories: the link to its target
		configs []string          // passed as configPaths
		want    string
		wantErr bool
	}{
		{name: "no declaration", files: map[string]string{"org": tools, "org/tools": "repositories: []\n"}},
		{name: "child config", files: map[string]string{"org": tools, "org/tools": declares}, want: declared},
		{
			name: "two levels down",
			files: map[string]string{
				"org":           tools,
				"org/tools":     "workspaces:\n  sub:\n    path: sub\n    type: config\n",
				"org/tools/sub": "workspaces:\n  old:\n    path: ../../old\n",
			},
			want: declared,
		},
		{
			name: "nested workspace entry",
			files: map[string]string{
				"org":       "workspaces:\n  group:\n    path: .\n    workspaces:\n      tools:\n        path: tools\n        type: config\n",
				"org/tools": declares,
			},
			want: declared,
		},
		{
			name:  "recursion turned off",
			files: map[string]string{"org": tools + "    sync:\n      recursive: false\n", "org/tools": declares},
			want:  declared,
		},
		{
			name:  "config workspace without a type",
			files: map[string]string{"org": "workspaces:\n  tools:\n    path: tools\n    sync:\n      recursive: true\n", "org/tools": declares},
			want:  declared,
		},
		{
			name:  "type conflicts with the source",
			files: map[string]string{"org": tools + "    source:\n      provider: gitlab\n      org: acme\n", "org/tools": declares},
			want:  declared,
		},
		{
			name:    "config outside the tree",
			files:   map[string]string{"other": tools, "other/tools": "workspaces:\n  old:\n    path: ../../org/old\n"},
			configs: []string{"other"},
			want:    declared,
		},
		{
			name: "through the parent of a config",
			files: map[string]string{
				"org":       "parent: ../base\n",
				"base":      "workspaces:\n  tools:\n    path: ../org/tools\n    type: config\n",
				"org/tools": declares,
			},
			want: declared,
		},
		{
			// Only from org/tools does the path of the shared file lead to org/old.
			name: "one config linked into two workspaces",
			files: map[string]string{
				".":          "workspaces:\n  first:\n    path: far/away/first\n    type: config\n",
				"org":        tools,
				"far/shared": declares,
			},
			links: map[string]string{"far/away/first": "far/shared", "org/tools": "far/shared"},
			want:  declared,
		},
		{
			name:  "linked config workspace directory",
			files: map[string]string{"org": tools, "far/away/tools": declares},
			dirs:  map[string]string{"org/tools": "far/away/tools"},
			want:  declared,
		},
		{
			// The first path to the shared directory does not lead to org/old.
			name: "one directory linked into two workspaces",
			files: map[string]string{
				"org":        "workspaces:\n  first:\n    path: ../far/first\n    type: config\n  later:\n    path: later\n    type: config\n",
				"org/later":  "workspaces:\n  tools:\n    path: ../tools\n    type: config\n",
				"far/shared": declares,
			},
			dirs: map[string]string{"far/first": "far/shared", "org/tools": "far/shared"},
			want: declared,
		},
		{
			name: "below a linked config workspace directory",
			files: map[string]string{
				"org":                tools,
				"far/away/tools":     "workspaces:\n  sub:\n    path: sub\n    type: config\n",
				"far/away/tools/sub": "repositories:\n  - path: ../../old\n    url: https://example.invalid/old.git\n",
			},
			dirs: map[string]string{"org/tools": "far/away/tools"},
			want: declared,
		},
		{
			name: "nested entry of a linked directory",
			files: map[string]string{
				"org":            "workspaces:\n  tools:\n    path: tools\n    workspaces:\n      old:\n        path: ../old\n",
				"far/away/tools": "repositories: []\n",
			},
			dirs: map[string]string{"org/tools": "far/away/tools"},
			want: declared,
		},
		{
			name: "parent of a linked directory",
			files: map[string]string{
				"org":            tools,
				"org/base":       "workspaces:\n  old:\n    path: ../old\n",
				"far/away/tools": "parent: ../base\n",
			},
			dirs: map[string]string{"org/tools": "far/away/tools"},
			want: declared,
		},
		{
			name: "linked directories that lead to each other",
			files: map[string]string{
				"org":   "workspaces:\n  a:\n    path: a\n    type: config\n  b:\n    path: b\n    type: config\n",
				"far/a": "workspaces:\n  b:\n    path: b\n    type: config\n",
				"far/b": "workspaces:\n  a:\n    path: a\n    type: config\n",
			},
			dirs: map[string]string{"org/a": "far/a", "org/b": "far/b", "far/a/b": "far/b", "far/b/a": "far/a"},
		},
		{name: "child names its parent", files: map[string]string{"org": tools, "org/tools": "parent: ..\nrepositories: []\n"}},
		{
			name: "configs that lead to each other",
			files: map[string]string{
				"org":       tools,
				"org/tools": "workspaces:\n  back:\n    path: ..\n    type: config\n",
			},
		},
		{
			name: "generated list reached again",
			files: map[string]string{
				".":   "workspaces:\n  org:\n    path: org\n    type: config\n",
				"org": "# AUTO-GENERATED by gz-git\nrepositories:\n  - path: old\n    url: https://example.invalid/old.git\n",
			},
		},
		{
			name: "config inside a git workspace",
			files: map[string]string{
				"org":       "workspaces:\n  tools:\n    path: tools\n    url: https://example.invalid/tools.git\n",
				"org/tools": declares,
			},
		},
		{name: "missing child config", files: map[string]string{"org": tools}},
		{name: "broken child config", files: map[string]string{"org": tools, "org/tools": "workspaces: ["}, wantErr: true},
		{name: "child config link leads nowhere", files: map[string]string{"org": tools}, links: map[string]string{"org/tools": "gone"}, wantErr: true},
		{
			name: "broken child config next to a declaration",
			files: map[string]string{
				"org":        "workspaces:\n  broken:\n    path: broken\n    type: config\n  tools:\n    path: tools\n    type: config\n",
				"org/broken": "workspaces: [",
				"org/tools":  declares,
			},
			want: declared,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			configIn := func(dir string) string {
				return filepath.Join(root, filepath.FromSlash(dir), ".gz-git.yaml")
			}
			for dir, content := range tc.files {
				writeAccessConfig(t, configIn(dir), content)
			}
			for dir, target := range tc.links {
				if err := os.MkdirAll(filepath.Dir(configIn(dir)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(configIn(target), configIn(dir)); err != nil {
					t.Fatal(err)
				}
			}
			for dir, target := range tc.dirs {
				link := filepath.Join(root, filepath.FromSlash(dir))
				if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, filepath.FromSlash(target)), link); err != nil {
					t.Fatal(err)
				}
			}
			orphan := filepath.Join(root, "org", "old")
			if err := os.MkdirAll(orphan, 0o755); err != nil {
				t.Fatal(err)
			}
			var configs []string
			for _, dir := range tc.configs {
				configs = append(configs, configIn(dir))
			}

			reason, err := WorkspaceRemovalVeto(orphan, false, configs...)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error %v", err, tc.wantErr)
			}
			if reason != tc.want {
				t.Errorf("reason = %q, want %q", reason, tc.want)
			}
		})
	}
}
