// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-core/cli"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposynccli"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/workspacecli"
)

func TestOutputPoliciesOnRegisteredTree(t *testing.T) {
	for _, root := range []*cobra.Command{
		fullCommandTree(),
		(reposynccli.CommandFactory{}).NewRootCmd(),
		(workspacecli.CommandFactory{}).NewRootCmd(),
	} {
		if err := cli.ValidateOutputTree(root); err != nil {
			t.Error(err)
		}
	}
}

func TestOutputPolicyRejectsUndeclaredHiddenCommand(t *testing.T) {
	root := &cobra.Command{Use: "root"}
	cli.DeclareTextOutput(root)
	root.AddCommand(&cobra.Command{Use: "new", Hidden: true})
	if err := cli.ValidateOutputTree(root); err == nil || !strings.Contains(err.Error(), "root new") {
		t.Fatalf("missing declaration was accepted: %v", err)
	}
}

func TestOutputConflictsBeforeOperation(t *testing.T) {
	for _, args := range [][]string{
		{"--json", "--format", "text"},
		{"--llm", "--full", "--summary"},
		{"--pretty", "--compact"},
		{"--output", "json", "-o", "text"},
		{"--quiet", "--verbose"},
	} {
		root := (workspacecli.CommandFactory{}).NewRootCmd()
		var global cli.GlobalFlags
		cli.AddGlobalV2Flags(root, &global)
		child, _, err := root.Find([]string{"sync"})
		if err != nil {
			t.Fatal(err)
		}
		ran := false
		child.RunE = func(*cobra.Command, []string) error { ran = true; return nil }
		root.SilenceErrors = true
		root.SetArgs(append([]string{"sync"}, args...))
		if err := root.Execute(); err == nil || ran {
			t.Errorf("sync %v reached handler: %v", args, err)
		}
	}
}

func TestBulkWatchOutput(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		reject bool
	}{
		{[]string{"--json"}, false},
		{[]string{"--llm"}, false},
		{[]string{"--output", "yaml"}, true},
		{[]string{"--json", "--pretty"}, true},
	} {
		flags := BulkCommandFlags{}
		var buf bytes.Buffer
		command := &cobra.Command{Use: "probe", SilenceUsage: true, SilenceErrors: true, RunE: func(*cobra.Command, []string) error {
			return writeBulkOutputTo(&buf, flags.Format, map[string]int{"count": 2})
		}}
		addBulkFlags(command, &flags)
		command.SetArgs(append([]string{"--watch"}, tc.args...))
		err := command.Execute()
		if tc.reject {
			if err == nil || buf.Len() != 0 {
				t.Errorf("%v: expected refusal before output, got %v %q", tc.args, err, buf.String())
			}
		} else if err != nil || !json.Valid(buf.Bytes()) || strings.Count(buf.String(), "\n") != 1 {
			t.Errorf("%v: expected one JSON line, got %v %q", tc.args, err, buf.String())
		}
	}
}
