// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"slices"
	"testing"
)

func TestIntegrateCapabilitiesReadsCommandDefinitions(t *testing.T) {
	doc := buildIntegrateCapabilities(integrateCmd, "test")
	if doc.Schema != IntegrateCapabilitiesSchema {
		t.Fatalf("schema = %s", doc.Schema)
	}
	if slices.Contains(doc.Operations, integrateCapabilitiesName) {
		t.Fatal("capabilities must not list itself")
	}
	if !slices.Contains(doc.Operations, "run") {
		t.Fatalf("operations = %v, want run", doc.Operations)
	}
	for _, flag := range []string{"--target", "--no-fetch", "--push-deadline", "--report-target-worktrees"} {
		if !slices.Contains(doc.Flags["run"], flag) {
			t.Fatalf("run flags = %v, want %s", doc.Flags["run"], flag)
		}
	}
	if !slices.Contains(doc.Flags["provision siblings acquire"], "--source") {
		t.Fatalf("nested operation missing: %v", doc.Operations)
	}
	for op, flags := range doc.Flags {
		if !slices.IsSorted(flags) || slices.Contains(flags, "--help") {
			t.Fatalf("%s flags = %v, want sorted without --help", op, flags)
		}
	}
}
