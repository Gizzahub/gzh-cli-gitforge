// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package workspacecli

import (
	"context"
	"fmt"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/config"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
)

// SpecLoader loads sync specifications from various sources.
type SpecLoader interface {
	Load(ctx context.Context, path string) (*ConfigData, error)
}

// ConfigData holds loaded configuration.
type ConfigData struct {
	Plan reposync.PlanRequest
	Run  reposync.RunOptions

	// StrategyDeclared reports that Plan.Options.DefaultStrategy comes from
	// the config or its parent chain, not from the built-in reset default.
	StrategyDeclared bool

	// StrategyInherited reports that the declaration comes from the parent
	// chain. A workspace entry naming this config is more specific than that.
	StrategyInherited bool
}

// overrideStrategy makes strategy apply to every repository of the plan,
// including the ones that declare their own.
func (d *ConfigData) overrideStrategy(strategy reposync.Strategy) {
	d.Plan.Options.DefaultStrategy = strategy
	for i := range d.Plan.Input.Repos {
		d.Plan.Input.Repos[i].Strategy = ""
	}
}

// parseStrategyOverride parses a --strategy value; "" means no override.
func parseStrategyOverride(value string) (reposync.Strategy, error) {
	if value == "" {
		return "", nil
	}
	cliutil.WarnRenamedStrategy(value, "--strategy")
	strategy, err := reposync.ParseStrategy(value)
	if err != nil {
		return "", fmt.Errorf("invalid --strategy: %w", err)
	}
	return strategy, nil
}

// FileSpecLoader loads specs from YAML files.
type FileSpecLoader struct{}

// Load reads and parses a YAML config file.
func (l FileSpecLoader) Load(ctx context.Context, path string) (*ConfigData, error) {
	data, err := config.ReadConfigFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}

	// Shared flat-schema decode; URL presence is validated by the parser.
	raw, err := config.ParseFlatRepositories(data)
	if err != nil {
		return nil, err
	}

	// Parse default strategy. Only a repositories list uses the nested and
	// inherited spellings; the workspace planners resolve their own.
	declaredStrategy := raw.Strategy
	if len(raw.Repositories) > 0 {
		declaredStrategy, err = config.ResolveFlatStrategy(path, raw)
		if err != nil {
			return nil, err
		}
	}
	defaultStrategy := reposync.StrategyReset
	if declaredStrategy != "" {
		cliutil.WarnRenamedStrategy(declaredStrategy, path)
		parsed, err := reposync.ParseStrategy(declaredStrategy)
		if err != nil {
			return nil, err
		}
		defaultStrategy = parsed
	}

	// Build repo specs
	configPath := path
	repos := make([]reposync.RepoSpec, 0, len(raw.Repositories))
	for i, r := range raw.Repositories {
		// Extract name from URL if not specified (URL presence is guaranteed by the parser)
		repoName := r.Name
		if repoName == "" {
			extracted, err := repository.ExtractRepoNameFromURL(r.URL)
			if err != nil {
				return nil, fmt.Errorf("repository[%d]: cannot extract name from URL %q: %w", i, gitcmd.RedactURL(r.URL), err)
			}
			repoName = extracted
		}

		// Default path to repo name if not specified
		path := r.Path
		if path == "" {
			path = repoName
		}

		// Per-repo branch override, fallback to top-level
		branch := string(r.Branch)
		if branch == "" {
			branch = string(raw.Branch)
		}

		spec := reposync.RepoSpec{
			Name:              repoName,
			Description:       r.Description,
			CloneURL:          r.URL,
			AdditionalRemotes: r.AdditionalRemotes,
			TargetPath:        path,
			Branch:            branch,
			Enabled:           r.Enabled,
			AssumePresent:     r.AssumePresent,
		}

		// Per-repo strategy override
		if declared := r.DeclaredStrategy(); declared != "" {
			cliutil.WarnRenamedStrategy(declared, configPath)
			parsed, err := reposync.ParseStrategy(declared)
			if err != nil {
				return nil, fmt.Errorf("repo %s: %w", repoName, err)
			}
			spec.Strategy = parsed
		}

		repos = append(repos, spec)
	}

	// Explicit values only; the legacy defaulting below cannot distinguish an
	// explicit zero from an omitted value and keeps it that way.
	run := reposync.RunOptions{}
	if raw.Parallel != nil {
		run.Parallel = *raw.Parallel
	}
	if raw.MaxRetries != nil {
		run.MaxRetries = *raw.MaxRetries
	}

	// Build result
	result := &ConfigData{
		Plan: reposync.PlanRequest{
			Input: reposync.PlanInput{
				Repos: repos,
			},
			Options: reposync.PlanOptions{
				Roots:           raw.Roots,
				DefaultStrategy: defaultStrategy,
				CleanupOrphans:  raw.CleanupOrphans != nil && *raw.CleanupOrphans,
			},
		},
		Run:               run,
		StrategyDeclared:  declaredStrategy != "",
		StrategyInherited: declaredStrategy != "" && raw.DeclaredStrategy() == "",
	}

	// Set defaults
	if result.Run.Parallel == 0 {
		result.Run.Parallel = repository.DefaultLocalParallel
	}
	if result.Run.MaxRetries == 0 {
		result.Run.MaxRetries = 3
	}

	return result, nil
}

// detectConfigFile searches upward from the given directory to $HOME for a
// .gz-git config file (priority: .gz-git.yaml > .gz-git.yml > .gz-git.json).
// This is a thin wrapper around config.DetectConfigFile.
func detectConfigFile(dir string) (string, error) {
	return config.DetectConfigFile(dir)
}
