// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"path/filepath"
	"testing"
)

// With --structure user the URL names two directories. Each URL must end up
// where the same URL without its credential does.
func TestCloneDestinationLeavesOutCredentials(t *testing.T) {
	for url, want := range map[string]string{
		"https://h.invalid/own/r.git?private_token=SECRET/x":             "own/r",
		"https://SECRET@h.invalid/own/r.git":                             "own/r",
		"https://u:SECRET@h.invalid/own/r":                               "own/r",
		"https://u:SECRET@h.invalid/own/r?private_token=SECRET":          "own/r",
		"https://u:SECRET@h.invalid/g/sub/r.git?private_token=x/SECRET":  "sub/r",
		"https://u:SEC/SECRET@h.invalid/r":                               "r",
		"git@h.invalid:own/r.git?private_token=a:SECRET/x":               "own/r",
		"git@h.invalid:r.git?private_token=x/SECRET":                     "r",
		"ssh://u:SECRET@h.invalid/own/r.git":                             "r",
		"ssh://u:SECRET@h.invalid:22/own/r.git":                          "22/r",
		"ssh://u:SECRET@h.invalid:22/own/r.git?private_token=a:SECRET/x": "22/r",
		"u:SECRET@h.invalid/own/r":                                       "r",
		"HTTPS://u:SECRET@h.invalid/own/r":                               "r",
		" ssh://u:SECRET@h.invalid/own/r.git ":                           "r",
		// Without a credential the directories stay as they were.
		"https://h.invalid/own/r.git":      "own/r",
		"https://h.invalid/g/sub/r":        "sub/r",
		"https://h.invalid/own/r?ref=a/b":  "r?ref=a/b",
		"https://h.invalid/r.git":          "r",
		"git@h.invalid:own/r.git":          "own/r",
		"git@h.invalid:g/sub/r.git":        "g/r",
		"git@h.invalid:r.git":              "r",
		"ssh://git@h.invalid/own/r.git":    "r",
		"ssh://git@h.invalid:22/own/r.git": "22/r",
		"/srv/a:b/own/repo@v1":             "b/repo@v1",
	} {
		got, err := (&client{}).resolveCloneDestination(url, "base", StructureUser)
		if err != nil || got != filepath.Join("base", filepath.FromSlash(want)) {
			t.Errorf("resolveCloneDestination(%q) = %q, %v; want base/%s", url, got, err, want)
		}
		assertNoSecret(t, "destination", got)
	}
}

// Like git@host:path this URL has no scheme, but it fails without a network.
func TestFailedCloneErrorHidesTokenParameter(t *testing.T) {
	_, err := NewClient().Clone(context.Background(), CloneOptions{
		URL:         "./missing.git?private_token=SECRET",
		Destination: filepath.Join(t.TempDir(), "r"),
	})
	if err == nil {
		t.Fatal("cloning a missing repository succeeded")
	}
	assertNoSecret(t, "error", err.Error())
}
