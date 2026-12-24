// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"context"
	"fmt"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// TagExists reports whether dir has a tag with exactly this name. It compares
// the name with the list of tags, because git does not look a name up exactly:
// rev-parse also accepts git describe output, and show-ref ignores case where
// the file system does.
//
// On macOS git composes the Unicode characters of its arguments, so it stores
// and lists a name in another form than the one given. Git therefore selects
// the candidates, and the comparison ignores that difference.
func (e *Executor) TagExists(ctx context.Context, dir, name string) (bool, error) {
	ref := "refs/tags/" + name
	// The C locale keeps the warning below in English.
	result, err := e.RunWithEnv(ctx, dir, []string{"LC_ALL=C"}, "for-each-ref", "--format=%(refname)", ref)
	if err != nil {
		return false, fmt.Errorf("failed to check tag existence: %w", err)
	}
	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to check tag existence: exit code %d: %s", result.ExitCode, result.Stderr)
	}
	ref = norm.NFC.String(ref)
	for line := range strings.Lines(norm.NFC.String(result.Stdout)) {
		if strings.TrimSpace(line) == ref {
			return true, nil
		}
	}
	// Git leaves a ref it cannot read out of the list and still succeeds.
	for line := range strings.Lines(norm.NFC.String(result.Stderr)) {
		if strings.HasSuffix(strings.TrimSpace(line), "ignoring broken ref "+ref) {
			return false, fmt.Errorf("failed to check tag existence: git cannot read %s", ref)
		}
	}
	return false, nil
}

// AllTagsPushArgs returns the git arguments that push every tag to remote.
func AllTagsPushArgs(remote string) []string {
	return []string{"push", remote, "--tags"}
}

// TagPushArgs returns the git arguments that push one tag to remote. An empty
// name is an error and never means every tag: it is usually an unset shell
// variable. A bare name could also select a branch, so the push uses the full
// ref. push.followTags must not add other tags to it.
func TagPushArgs(remote, name string) ([]string, error) {
	if name == "" {
		return nil, fmt.Errorf("tag name is required")
	}
	if err := SanitizeBranchName(name); err != nil {
		return nil, fmt.Errorf("invalid tag name: %w", err)
	}
	return []string{"push", "--no-follow-tags", remote, "refs/tags/" + name}, nil
}
