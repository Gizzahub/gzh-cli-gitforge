// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"context"
	"fmt"
)

// TagExists reports whether dir has a tag with exactly this name. rev-parse
// would guess: it also accepts git describe output and a branch that is itself
// named refs/tags/NAME.
func (e *Executor) TagExists(ctx context.Context, dir, name string) (bool, error) {
	result, err := e.Run(ctx, dir, "show-ref", "--verify", "--quiet", "refs/tags/"+name)
	if err != nil {
		return false, fmt.Errorf("failed to check tag existence: %w", err)
	}
	switch result.ExitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, fmt.Errorf("failed to check tag existence: exit code %d: %s", result.ExitCode, result.Stderr)
	}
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
