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
		inherits = "parent: ../../far/away/base.yaml\n"
		mine     = "repositories:\n  - path: mine\n    url: https://example.invalid/mine.git\n"
		toMiddle = "parent: ../../shared\n"
	)
	// Only from shared, which has no list of its own, does the path lead to org/old.
	middle := map[string]string{
		"shared/.gz-git.yaml":       "parent: top/deep/base.yaml\n",
		"shared/top/deep/base.yaml": "repositories:\n  - path: ../org/old\n    url: https://example.invalid/old.git\n",
	}
	for _, tc := range []struct {
		name    string
		files   map[string]string
		parents map[string]string // files that only parent: names, by path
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
			dirs:    map[string]string{"org/a": "far/a", "org/b": "far/b", "far/a/b": "far/b", "far/b/a": "far/a"},
			wantErr: true,
		},
		// From the directory of the parent its path does not lead to org/old.
		{
			name:    "list inherited from the parent",
			files:   map[string]string{"org": tools, "org/tools": inherits},
			parents: map[string]string{"far/away/base.yaml": declares},
			want:    declared,
		},
		{
			name:    "empty list inherits",
			files:   map[string]string{"org": tools, "org/tools": inherits + "repositories: []\n"},
			parents: map[string]string{"far/away/base.yaml": declares},
			want:    declared,
		},
		{
			name:    "list inherited from the grandparent",
			files:   map[string]string{"org": tools, "org/tools": inherits},
			parents: map[string]string{"far/away/base.yaml": "parent: up/top.yaml\n", "far/away/up/top.yaml": declares},
			want:    declared,
		},
		{
			name:    "list inherited in a linked directory",
			files:   map[string]string{"org": tools, "real/deep/down/tools": "parent: ../../../../far/away/base.yaml\n"},
			parents: map[string]string{"far/away/base.yaml": declares},
			dirs:    map[string]string{"org/tools": "real/deep/down/tools"},
			want:    declared,
		},
		{
			name:    "parent inherits the list",
			files:   map[string]string{"org": tools, "org/tools": toMiddle},
			parents: middle,
			want:    declared,
		},
		{
			name:    "parent of a config with its own list inherits",
			files:   map[string]string{"org": tools, "org/tools": toMiddle + mine},
			parents: middle,
			want:    declared,
		},
		{
			name:    "parent of a workspace config inherits",
			files:   map[string]string{"org": tools, "org/tools": toMiddle + "kind: workspace\n"},
			parents: middle,
			want:    declared,
		},
		{
			name:    "list inherited from a generated config",
			files:   map[string]string{"org": tools, "org/tools": "parent: ../gen.yaml\n"},
			parents: map[string]string{"org/gen.yaml": "# AUTO-GENERATED\n" + declares},
			want:    declared,
		},
		{
			name:    "generated config inherits the list",
			files:   map[string]string{"org": "# AUTO-GENERATED\nparent: ../shared/base.yaml\nrepositories: []\n"},
			parents: map[string]string{"shared/base.yaml": "repositories:\n  - path: old\n    url: https://example.invalid/old.git\n"},
			want:    declared,
		},
		{
			name:    "own list replaces that of the parent",
			files:   map[string]string{"org": tools, "org/tools": inherits + mine},
			parents: map[string]string{"far/away/base.yaml": declares},
		},
		{
			name:  "list of the parent replaces that of the grandparent",
			files: map[string]string{"org": tools, "org/tools": inherits},
			parents: map[string]string{
				"far/away/base.yaml":   "parent: up/top.yaml\n" + mine,
				"far/away/up/top.yaml": declares,
			},
		},
		{
			name:    "workspace config inherits no list",
			files:   map[string]string{"org": tools, "org/tools": inherits + "kind: workspace\n"},
			parents: map[string]string{"far/away/base.yaml": declares},
		},
		{
			name:    "config with workspaces inherits no list",
			files:   map[string]string{"org": tools, "org/tools": inherits + "workspaces:\n  mine:\n    path: mine\n"},
			parents: map[string]string{"far/away/base.yaml": declares},
		},
		{
			name:  "name in a gzh list",
			files: map[string]string{"org": "repositories:\n  - name: old\n    path: moved\n    clone_url: https://example.invalid/old.git\n"},
			want:  declared,
		},
		{
			name:  "name in the gzh list of a child",
			files: map[string]string{"org": tools, "org/tools": "repositories:\n  - name: ../old\n    path: moved\n    clone_url: https://example.invalid/old.git\n"},
			want:  declared,
		},
		{
			name:  "name in a gzh list with a leading slash",
			files: map[string]string{"org": "repositories:\n  - name: /old\n    path: moved\n    clone_url: https://example.invalid/old.git\n"},
			want:  declared,
		},
		{
			name:  "path in a gzh list",
			files: map[string]string{"org": tools, "org/tools": "repositories:\n  - name: other\n    path: ../old\n    clone_url: https://example.invalid/old.git\n"},
			want:  declared,
		},
		{
			name:  "gzh list marked by its organization",
			files: map[string]string{"org": tools, "org/tools": "organization: acme\nrepositories:\n  - name: ../old\n    path: moved\n    url: https://example.invalid/old.git\n"},
			want:  declared,
		},
		{
			name:  "name in a flat list",
			files: map[string]string{"org": tools, "org/tools": "repositories:\n  - name: ../old\n    path: moved\n    url: https://example.invalid/old.git\n"},
		},
		{
			name:  "name in the gzh list of a workspace config",
			files: map[string]string{"org": tools, "org/tools": "kind: workspace\nrepositories:\n  - name: ../old\n    path: moved\n    clone_url: https://example.invalid/old.git\n"},
		},
		{
			name:  "name in a generated gzh list",
			files: map[string]string{"org": "# AUTO-GENERATED\nrepositories:\n  - name: old\n    path: moved\n    clone_url: https://example.invalid/old.git\n"},
		},
		{
			name:    "path in an inherited gzh list",
			files:   map[string]string{"org": tools, "org/tools": inherits},
			parents: map[string]string{"far/away/base.yaml": "organization: acme\nrepositories:\n  - name: other\n    path: ../old\n    url: https://example.invalid/old.git\n"},
			want:    declared,
		},
		{
			name:    "name in an inherited gzh list",
			files:   map[string]string{"org": tools, "org/tools": inherits},
			parents: map[string]string{"far/away/base.yaml": "organization: acme\nrepositories:\n  - name: ../old\n    path: moved\n    url: https://example.invalid/old.git\n"},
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
			for file, content := range tc.parents {
				writeAccessConfig(t, filepath.Join(root, filepath.FromSlash(file)), content)
			}
			for dir, target := range tc.links {
				linkTo(t, configIn(target), configIn(dir))
			}
			for dir, target := range tc.dirs {
				linkTo(t, filepath.Join(root, filepath.FromSlash(target)), filepath.Join(root, filepath.FromSlash(dir)))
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

func linkTo(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
