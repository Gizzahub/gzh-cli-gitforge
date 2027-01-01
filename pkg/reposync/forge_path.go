// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
)

// ValidateForgeRepoPath rejects a target path derived from forge-supplied
// repository names that could leave the target directory. relPath is the part
// below the target directory: validate it before joining, so that a base path
// the user chose, such as ../repos, stays allowed.
//
// "." and ".." components are refused even when the cleaned path would stay
// inside the target directory, because "a/b/.." silently aliases the directory
// of another repository. ".git" components are refused because a clone there
// would supply the git config and hooks of the directory that contains it.
// Surrounding white space is refused because it is trimmed from git arguments,
// so git would receive a different path, such as ".git" for ".git ".
//
// Backslashes and colons are refused on every platform. Windows reads them as
// separators, drives and streams, and a config generated elsewhere can be used
// there.
func ValidateForgeRepoPath(repo *provider.Repository, relPath string) error {
	safe := filepath.IsLocal(relPath) && !strings.ContainsAny(relPath, `\:`)
	for _, component := range strings.Split(filepath.ToSlash(relPath), "/") {
		if isDotOrGitAlias(component) || strings.TrimSpace(component) != component {
			safe = false
		}
	}
	if safe {
		return nil
	}

	name := repo.FullName
	if name == "" {
		name = repo.Name
	}
	return fmt.Errorf("repository %q: path %q is not a safe location inside the target directory", name, relPath)
}

// isDotOrGitAlias reports whether a file system could open component as ".",
// ".." or ".git". Like git's own checks, it ignores what NTFS and HFS+ ignore:
// trailing dots and spaces, and invisible format characters. It also knows the
// NTFS short name of ".git". The caller refuses ":stream" suffixes.
func isDotOrGitAlias(component string) bool {
	name := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, component)
	name = strings.TrimRight(name, ". ")
	return name == "" || strings.EqualFold(name, ".git") || strings.EqualFold(name, "git~1")
}
