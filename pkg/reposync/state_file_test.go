// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFileStateStoreKeepsCredentialsOutAndResumes(t *testing.T) {
	const cloneURL = "https://user:FAKESECRET@host.invalid/o/app.git"
	enabled := true
	done := RepoSpec{
		Name:        "app",
		Description: "mirror of " + cloneURL,
		Provider:    "gitlab",
		CloneURL:    cloneURL,
		AdditionalRemotes: map[string]string{
			"mirror": "https://host.invalid/o/app.git?private_token=FAKESECRET",
		},
		TargetPath:           "/work/app",
		Branch:               "main",
		StrictBranchCheckout: true,
		Strategy:             StrategyPull,
		Enabled:              &enabled,
		AssumePresent:        true,
		Auth: AuthConfig{
			Token:         "FAKESECRET",
			Provider:      "gitlab",
			SSHKeyPath:    "/keys/id",
			SSHKeyContent: "FAKESECRET",
			SSHPort:       2222,
		},
	}
	failed := RepoSpec{Name: "lib", CloneURL: cloneURL, TargetPath: "/work/lib"}
	state := RunState{Items: []RunStateItem{
		{Repo: done, Status: RunStatusDone, Message: "cloned " + cloneURL},
		{Repo: failed, Status: RunStatusFailed, Message: "fatal: unable to access '" + cloneURL + "/'"},
	}}

	path := filepath.Join(t.TempDir(), "state.json")
	store := NewFileStateStore(path)
	if err := store.Save(context.Background(), state); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "FAKESECRET") {
		t.Errorf("state file contains a credential:\n%s", data)
	}
	if !strings.Contains(string(data), "https://user:***@host.invalid/o/app.git") {
		t.Errorf("state file lost the readable part of the URL:\n%s", data)
	}

	// The run still uses the specs after saving them.
	if got := state.Items[0].Repo; got.CloneURL != cloneURL || got.Auth.Token != "FAKESECRET" ||
		!strings.HasSuffix(got.AdditionalRemotes["mirror"], "=FAKESECRET") {
		t.Errorf("Save changed the caller's state: %+v", got)
	}

	loaded, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := loaded.Items[0].Repo.Auth, (AuthConfig{Provider: "gitlab", SSHKeyPath: "/keys/id", SSHPort: 2222}); got != want {
		t.Errorf("loaded auth = %+v, want %+v", got, want)
	}

	// The first spec sets every field, so a field that Save does not copy is zero.
	spec := reflect.ValueOf(loaded.Items[0].Repo)
	for i := range spec.NumField() {
		if spec.Field(i).IsZero() {
			t.Errorf("Save dropped RepoSpec.%s: set it in this test and keep or redact it in withoutCredentials",
				spec.Type().Field(i).Name)
		}
	}

	plan := filterCompleted(Plan{Actions: []Action{{Repo: done}, {Repo: failed}}}, loaded)
	if len(plan.Actions) != 1 || plan.Actions[0].Repo.TargetPath != "/work/lib" {
		t.Fatalf("resume kept %+v, want only the failed repository", plan.Actions)
	}
	if got := plan.Actions[0].Repo.CloneURL; got != cloneURL {
		t.Errorf("resume uses clone URL %q, want the one from the plan", got)
	}
}
