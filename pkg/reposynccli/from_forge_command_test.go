// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposynccli

import (
	"io"
	"testing"
)

// The old flag still works, so that existing scripts do not break.
func TestFromForgeDeleteOrphansFlags(t *testing.T) {
	cmd := CommandFactory{}.newFromForgeCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	current, old := cmd.Flags().Lookup("delete-orphans"), cmd.Flags().Lookup("cleanup-orphans")
	if current == nil || old == nil {
		t.Fatalf("flags = %v, %v, want both", current, old)
	}
	if current.Deprecated != "" || old.Deprecated == "" {
		t.Errorf("deprecated = %q, %q, want only the old flag", current.Deprecated, old.Deprecated)
	}

	if err := cmd.ParseFlags([]string{"--cleanup-orphans"}); err != nil {
		t.Fatal(err)
	}
	if got := current.Value.String(); got != "true" {
		t.Errorf("--delete-orphans = %s after --cleanup-orphans, want true", got)
	}
}
