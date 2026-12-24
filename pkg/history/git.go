// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package history

import (
	"context"
	"fmt"
	"strings"
)

// gitOutput returns the stdout of a git command that has to succeed.
//
// The executor reports a failed git command only through Result.ExitCode, so a
// caller that checks err alone reads a failure as an empty history. An empty
// repository is told apart from a failure by asking for any commit at all,
// because `git log` and `git blame` exit non-zero in both cases.
func gitOutput(ctx context.Context, executor GitExecutor, repoPath string, args ...string) (string, error) {
	result, err := executor.Run(ctx, repoPath, args...)
	if err != nil {
		return "", err
	}
	if result.ExitCode == 0 {
		return result.Stdout, nil
	}

	anyCommit, err := executor.Run(ctx, repoPath, "rev-list", "--max-count=1", "--all")
	if err == nil && anyCommit.ExitCode == 0 && strings.TrimSpace(anyCommit.Stdout) == "" {
		return "", ErrEmptyHistory
	}

	return "", fmt.Errorf("git %s exited %d: %s",
		args[0], result.ExitCode, strings.TrimSpace(result.Stderr))
}
