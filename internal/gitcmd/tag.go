// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// TagExists reports whether dir has a tag with exactly this name. It compares
// the name with the list of tags, because git does not look a name up exactly:
// rev-parse also accepts git describe output, and show-ref ignores case where
// the file system does.
func (e *Executor) TagExists(ctx context.Context, dir, name string) (bool, error) {
	result, err := e.Run(ctx, dir, "for-each-ref", "--format=%(refname)", "refs/tags/")
	if err != nil {
		return false, fmt.Errorf("failed to check tag existence: %w", err)
	}
	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to check tag existence: exit code %d: %s", result.ExitCode, result.Stderr)
	}
	return slices.Contains(strings.Split(result.Stdout, "\n"), "refs/tags/"+name), nil
}

// TagPushArgs returns the git arguments that push one tag to remote, or every
// tag when name is empty. A bare name could also select a branch, so a named
// push uses the full ref. push.followTags must not add other tags to it.
func TagPushArgs(remote, name string) ([]string, error) {
	if name == "" {
		return []string{"push", remote, "--tags"}, nil
	}
	if err := SanitizeBranchName(name); err != nil {
		return nil, fmt.Errorf("invalid tag name: %w", err)
	}
	return []string{"push", "--no-follow-tags", remote, "refs/tags/" + name}, nil
}
