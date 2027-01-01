// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
)

// ValidateForgeRepoPath rejects a target path derived from forge-supplied
// repository names that could leave the target directory. relPath is the part
// below the target directory: validate it before joining, so that a base path
// the user chose, such as ../repos, stays allowed.
//
// "." and ".." components are refused even when the cleaned path would stay
// inside the target directory, because "a/b/.." silently aliases the directory
// of another repository.
func ValidateForgeRepoPath(repo *provider.Repository, relPath string) error {
	safe := filepath.IsLocal(relPath)
	for _, component := range strings.Split(filepath.ToSlash(relPath), "/") {
		if component == "." || component == ".." {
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
	return fmt.Errorf("repository %q: path %q is not a location inside the target directory", name, relPath)
}
