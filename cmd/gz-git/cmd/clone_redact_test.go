// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
)

func TestCloneStructuredOutputHidesCredentials(t *testing.T) {
	result := &repository.BulkCloneResult{
		Repositories: []repository.RepositoryCloneResult{
			{URL: "https://u:SECRET@h.invalid/own/a.git", RelativePath: "a", Status: "cloned"},
			{URL: "ssh://git@h.invalid/own/b.git?private_token=SECRET/x", RelativePath: "b", Status: "cloned"},
			{URL: "git@h.invalid:own/c.git", RelativePath: "c", Status: "cloned"},
			{URL: "https://h.invalid/own/d?ref=x", RelativePath: "d", Status: "cloned"},
		},
	}

	for _, format := range []string{"json", "llm"} {
		out := captureStdout(t, func() {
			if err := displayCloneResultsStructured(result, format); err != nil {
				t.Errorf("%s: %v", format, err)
			}
		})
		if strings.Contains(out, "SECRET") {
			t.Errorf("%s output contains the token: %s", format, out)
		}
		for _, want := range []string{
			"https://u:***@h.invalid/own/a.git",
			"ssh://git@h.invalid/own/b.git?private_token=***",
			"git@h.invalid:own/c.git",
			"https://h.invalid/own/d?ref=x",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s output lacks %q: %s", format, want, out)
			}
		}
	}

	// Callers of the library still get the URL that git used.
	if got := result.Repositories[0].URL; got != "https://u:SECRET@h.invalid/own/a.git" {
		t.Errorf("result URL = %q, want the original", got)
	}
}
