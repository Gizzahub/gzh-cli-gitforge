// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposynccli

import (
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
)

func TestBuildTargetPath(t *testing.T) {
	tests := []struct {
		name      string
		subgroups bool
		mode      string
		repoName  string
		fullName  string
		want      string // empty when rejected
	}{
		{"name", false, "", "repo", "org/repo", "../repos/repo"},
		{"flat", true, "flat", "repo", "org/sub/repo", "../repos/org-sub-repo"},
		{"nested", true, "nested", "repo", "org/sub/repo", "../repos/org/sub/repo"},
		{"unknown mode", true, "other", "repo", "org/sub/repo", "../repos/repo"},

		{"name climbs out", false, "", "../evil", "org/evil", ""},
		{"name is parent", false, "", "..", "org/..", ""},
		{"flat is parent", true, "flat", "x", "..", ""},
		{"nested climbs out", true, "nested", "x", "org/../../evil", ""},
		// The compact output omits this path and would load ".." by name.
		{"nested ends in parent", true, "nested", "..", "org/sub/..", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &provider.Repository{Name: tt.repoName, FullName: tt.fullName}
			got, err := buildTargetPath(repo, &ConfigGenerateOptions{
				Path:             "../repos",
				IncludeSubgroups: tt.subgroups,
				SubgroupMode:     tt.mode,
			})

			if tt.want == "" {
				if err == nil {
					t.Fatalf("accepted %q", got)
				}
				if !strings.Contains(err.Error(), tt.fullName) {
					t.Errorf("error %q does not name repository %q", err, tt.fullName)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("path = %q, want %q", got, tt.want)
			}
		})
	}
}
