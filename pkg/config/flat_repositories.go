// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package config

import (
	"cmp"
	"fmt"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// FlatRepositories is the neutral representation of the flat repositories
// YAML schema (the `repositories` array format) shared by the workspace and
// reposync CLI loaders. It records only what the document says: optional
// fields use pointers so an omitted value stays distinguishable from an
// explicit zero, and no CLI defaults, inheritance, or provider resolution
// are applied here. Consumers keep their own compatibility policy.
type FlatRepositories struct {
	// Meta information.
	Version  int        `yaml:"version,omitempty"`
	Kind     ConfigKind `yaml:"kind,omitempty"`
	Metadata *Metadata  `yaml:"metadata,omitempty"`
	Parent   string     `yaml:"parent,omitempty"`

	// Nested spellings of the sync strategy; see DeclaredStrategy.
	Sync     FlatSync     `yaml:"sync,omitempty"`
	Defaults FlatDefaults `yaml:"defaults,omitempty"`

	// Sync settings.
	Strategy             string     `yaml:"strategy"`
	Parallel             *int       `yaml:"parallel"`
	MaxRetries           *int       `yaml:"maxRetries"`
	Resume               bool       `yaml:"resume"`
	DryRun               bool       `yaml:"dryRun"`
	CleanupOrphans       *bool      `yaml:"cleanupOrphans"`
	StrictBranchCheckout bool       `yaml:"strictBranchCheckout"` // default: false (lenient)
	Branch               FlexBranch `yaml:"branch"`
	Roots                []string   `yaml:"roots"`
	Repositories         []FlatRepo `yaml:"repositories"`
}

// FlatSync decodes only the strategy of a `sync` block. The other fields stay
// undecoded so an unrelated mistake in them does not reject the document.
type FlatSync struct {
	Strategy string `yaml:"strategy,omitempty"`
}

// FlatDefaults decodes only the sync strategy of a `defaults` block.
type FlatDefaults struct {
	Sync FlatSync `yaml:"sync,omitempty"`
}

// DeclaredStrategy returns the document-wide sync strategy the document
// itself declares, or "" when it declares none. A repositories list reads
// strategy, sync.strategy, defaults.sync.strategy. Any other document, which
// is reached only as a parent, keeps the order of Config.GetSyncStrategy so
// that one file never means two strategies.
func (d *FlatRepositories) DeclaredStrategy() string {
	if len(d.Repositories) == 0 {
		return cmp.Or(d.Sync.Strategy, d.Defaults.Sync.Strategy, d.Strategy)
	}
	return cmp.Or(d.Strategy, d.Sync.Strategy, d.Defaults.Sync.Strategy)
}

// DeclaredStrategy returns the entry's own sync strategy (strategy, then
// sync.strategy), or "" when it declares none.
func (r *FlatRepo) DeclaredStrategy() string {
	if r.Strategy != "" {
		return r.Strategy
	}
	return r.Sync.Strategy
}

// ResolveFlatStrategy returns the document-wide sync strategy of doc, read
// from path: its own declaration, or else the nearest one up its parent
// chain. It returns "" when nothing in the chain declares one. An unreadable
// or cyclic chain is an error, because the strategy it may declare is then
// unknown and a caller's fallback could discard local work.
func ResolveFlatStrategy(path string, doc FlatRepositories) (string, error) {
	current, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve config path %s: %w", path, err)
	}
	visited := map[string]bool{current: true}
	for {
		if strategy := doc.DeclaredStrategy(); strategy != "" {
			return strategy, nil
		}
		if doc.Parent == "" {
			return "", nil
		}
		dir, file, err := ResolveParentConfigFile(filepath.Dir(current), doc.Parent)
		if err != nil {
			return "", fmt.Errorf("resolve parent %q of %s: %w", doc.Parent, current, err)
		}
		next := filepath.Join(dir, file)
		if visited[next] {
			return "", fmt.Errorf("circular parent reference in %s: %s", current, next)
		}
		visited[next] = true

		data, err := ReadConfigFile(next)
		if err != nil {
			return "", fmt.Errorf("read parent config of %s for its sync strategy: %w", current, err)
		}
		doc, err = ParseFlatRepositories(data)
		if err != nil {
			return "", fmt.Errorf("parent config %s: %w", next, err)
		}
		current = next
	}
}

// FlatRepo is a single entry of the flat repositories list.
type FlatRepo struct {
	Name                 string            `yaml:"name"`
	Description          string            `yaml:"description"` // optional: human-readable description
	Provider             string            `yaml:"provider"`
	URL                  string            `yaml:"url"`
	AdditionalRemotes    map[string]string `yaml:"additionalRemotes"` // additional git remotes (name: url)
	Path                 string            `yaml:"path"`
	Branch               FlexBranch        `yaml:"branch"`               // optional: branch to checkout after clone/update
	StrictBranchCheckout *bool             `yaml:"strictBranchCheckout"` // optional: override global setting (nil = use global)
	Strategy             string            `yaml:"strategy"`
	Sync                 FlatSync          `yaml:"sync"`          // optional: nested spelling of strategy
	Enabled              *bool             `yaml:"enabled"`       // optional: if false, exclude from sync (default: true)
	AssumePresent        bool              `yaml:"assumePresent"` // if true, skip clone check (assume already exists)
}

// ParseFlatRepositories decodes data as a flat repositories document and
// performs the format validation shared by every consumer of the schema:
// YAML well-formedness and per-entry URL presence. It applies no defaults
// and resolves no inheritance, so callers decide what an omitted or explicit
// zero value means.
func ParseFlatRepositories(data []byte) (FlatRepositories, error) {
	var doc FlatRepositories
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return FlatRepositories{}, fmt.Errorf("parse flat repositories YAML: %w", err)
	}

	for i := range doc.Repositories {
		if doc.Repositories[i].URL == "" {
			return FlatRepositories{}, fmt.Errorf("repository[%d]: missing URL", i)
		}
	}

	return doc, nil
}
