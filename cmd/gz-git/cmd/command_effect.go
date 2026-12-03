// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"strings"

	"github.com/spf13/cobra"
)

// A command's effect is a fact about what it can change, not a statement of
// who may run it. The CLI cannot tell a person from an agent, so the policy
// that maps effects to "allowed" lives with the caller (the agent hook reads
// the declarations from `gz-git help --all --format json`). Declaring the
// policy here too would give it two owners that drift apart.
//
// A declaration is the upper bound across all flags: a command that mutates
// only when a flag is set is still declared mutating. Read-only means the
// command changes no repository, remote, forge, config, credential or run
// state. Printing, writing only a file the caller names (for example
// --output), temporary files and directories that are always removed, and
// gz-git's own empty config directories created on first use stay read-only.
// A file gz-git keeps on its own initiative (history snapshots, failure
// diagnostics under its state directory) is declared as filesystem. A fetch
// updates remote-tracking refs and is declared (tracking-refs), so a consumer
// allows it deliberately rather than by omission.
//
// Git keeps a branch's upstream in .git/config (branch.<name>.*), so a command
// that can create a tracking branch or delete a local branch in an existing
// repository declares config as well as refs. The config of a repository the
// command itself creates is part of that new directory (filesystem).
//
// arbitrary means gz-git itself launches a program chosen by configuration, a
// flag, the environment or the repository (hooks in a gz-git config,
// $EDITOR). gz-git builds, runs, and lints no repository code, so the
// integrate engine launches no such program. Programs that git or Worktrunk run on
// their own behalf (hooks, credential helpers, ssh, filters) are not counted:
// nearly every mutating command can trigger one, so counting them would leave
// the target with nothing to distinguish.

const (
	effectReadOnly   = "read-only"
	effectMutating   = "mutating"
	effectUndeclared = "undeclared"
)

// Mutation targets. Consumers match these strings, so they are a contract:
// add new ones, never rename.
const (
	mutatesWorktree     = "worktree"      // working-tree files or index of an existing repository
	mutatesRefs         = "refs"          // local branches, tags, HEAD, stash, commits
	mutatesTrackingRefs = "tracking-refs" // remote-tracking refs only
	mutatesRemote       = "remote"        // pushes to or deletes on a git remote
	mutatesForge        = "forge"         // objects created or changed through a forge API
	mutatesFilesystem   = "filesystem"    // directories or kept files created or removed (clones, git worktrees, diagnostics)
	mutatesConfig       = "config"        // gz-git config, profiles, or git config
	mutatesCredentials  = "credentials"   // OS keychain tokens
	mutatesRunState     = "run-state"     // task run records
	mutatesArbitrary    = "arbitrary"     // gz-git launches a caller- or repository-chosen program
)

var knownMutationTargets = map[string]bool{
	mutatesWorktree: true, mutatesRefs: true, mutatesTrackingRefs: true, mutatesRemote: true,
	mutatesForge: true, mutatesFilesystem: true, mutatesConfig: true, mutatesCredentials: true,
	mutatesRunState: true, mutatesArbitrary: true,
}

// commandEffects declares every runnable command, keyed by its path below
// the root ("" is the root itself). TestEveryRunnableCommandDeclaresEffect
// fails when a runnable command is missing here or an entry names no command.
// Lookup is exact-key only: declaredEffect never matches a prefix, a
// substring, or a nearest ancestor. A group parent is a runnable help-only
// command, so it declares read-only like any other printer — but an unknown
// or retired subcommand never resolves to the parent's leaf effects either:
// the parent's NoArgs refuses (exit 1) before RunE, and a probe key like
// "branch tyop" matches no key here, so it reads undeclared and consumers
// fail closed on it. The exact-key rule is what keeps that refusal from
// ever being shadowed by an unrelated leaf entry.
var commandEffects = map[string][]string{
	"":                      nil,
	"help":                  nil,
	"gen-docs":              {mutatesFilesystem},
	"task-sync-apply":       {mutatesWorktree, mutatesRefs},
	"task-sync-apply-v2":    {mutatesWorktree, mutatesRefs},
	"task-sync-recovery":    {mutatesWorktree, mutatesRefs, mutatesFilesystem},
	"version":               nil,
	"capability":            nil,
	"schema":                nil,
	"completion bash":       nil,
	"completion fish":       nil,
	"completion powershell": nil,
	"completion zsh":        nil,

	// Group parents print help only, so each declares read-only; the
	// exact-key rule above keeps an unknown subcommand off this table.
	"branch":                       nil,
	"cleanup":                      nil,
	"config":                       nil,
	"config profile":               nil,
	"config token":                 nil,
	"conflict":                     nil,
	"forge":                        nil,
	"forge bootstrap":              nil,
	"forge config":                 nil,
	"handoff":                      nil,
	"history":                      nil,
	"integrate provision":          nil,
	"integrate provision siblings": nil,
	"pr":                           nil,
	"run":                          nil,
	"stash":                        nil,
	"tag":                          nil,
	"worktree":                     nil,
	"workspace":                    nil,

	"branch list": nil,
	"branch name": nil,
	"clean":       {mutatesWorktree},
	"clone":       {mutatesFilesystem, mutatesWorktree, mutatesRefs, mutatesTrackingRefs, mutatesArbitrary},
	"commit":      {mutatesWorktree, mutatesRefs, mutatesArbitrary},
	"diff":        nil,
	"doctor":      nil,
	"exec":        {mutatesArbitrary},
	"fetch":       {mutatesRefs, mutatesTrackingRefs},
	"info":        nil,
	"observe":     {mutatesArbitrary},
	"pull":        {mutatesWorktree, mutatesRefs, mutatesTrackingRefs},
	"push":        {mutatesTrackingRefs, mutatesRemote, mutatesConfig},
	"status":      {mutatesTrackingRefs},
	"switch":      {mutatesWorktree, mutatesRefs, mutatesConfig},
	"sync":        {mutatesFilesystem, mutatesWorktree, mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesConfig, mutatesArbitrary},
	"update":      {mutatesWorktree, mutatesRefs, mutatesTrackingRefs},
	"watch":       nil,

	"cleanup branch": {mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesConfig},
	"cleanup wizard": {mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesConfig},

	"config hierarchy":      nil,
	"config show":           nil,
	"config init":           {mutatesConfig},
	"config recommended":    {mutatesConfig},
	"config profile list":   nil,
	"config profile show":   nil,
	"config profile create": {mutatesConfig},
	"config profile delete": {mutatesConfig},
	"config profile use":    {mutatesConfig},
	"config token get":      nil,
	"config token set":      {mutatesCredentials},
	"config token delete":   {mutatesCredentials},

	"conflict detect": nil,

	"forge config generate": {mutatesConfig},
	"forge bootstrap plan":  {},
	"forge bootstrap apply": {mutatesFilesystem, mutatesWorktree, mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesForge},
	"forge from":            {mutatesFilesystem, mutatesWorktree, mutatesRefs, mutatesTrackingRefs},
	"forge setup":           {mutatesFilesystem, mutatesWorktree, mutatesRefs, mutatesTrackingRefs, mutatesConfig},
	"forge status":          {mutatesTrackingRefs, mutatesFilesystem},

	"handoff check": nil,
	"handoff start": {mutatesWorktree, mutatesRefs, mutatesTrackingRefs},
	"handoff end":   {mutatesWorktree, mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesConfig},

	"history blame":        nil,
	"history contributors": nil,
	"history file":         nil,
	"history stats":        nil,

	// Plans fetch the target unconditionally and pass --no-tags, so tag
	// auto-follow cannot create local tags. Tracking refs are their whole
	// footprint. run also fast-forwards a checked-out target and reclaims the task worktree and
	// branch.
	"integrate":                            nil,
	"integrate queue":                      {mutatesTrackingRefs},
	"integrate provision siblings acquire": {mutatesFilesystem},
	"integrate provision siblings inspect": nil,
	"integrate provision siblings release": {mutatesFilesystem},
	"integrate run":                        {mutatesWorktree, mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesFilesystem, mutatesConfig},
	"integrate cleanup":                    {mutatesFilesystem, mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesConfig},
	"integrate push-ref":                   {mutatesTrackingRefs, mutatesRemote},
	"integrate reclaim-ref":                {mutatesTrackingRefs, mutatesRemote},
	"integrate receipt":                    nil,

	"pr create": {mutatesForge},

	// Commands that list worktrees run `wt list`, and Worktrunk caches the
	// default branch in .git/config (worktrunk.default-branch).
	"run doctor":      {mutatesConfig},
	"run list":        {mutatesConfig, mutatesRunState},
	"run status":      {mutatesConfig, mutatesRunState},
	"run recover":     {mutatesRunState},
	"run import-ce":   {mutatesRunState},
	"run abort":       {mutatesRunState},
	"run start":       {mutatesFilesystem, mutatesRefs, mutatesConfig, mutatesRunState},
	"run discard":     {mutatesFilesystem, mutatesRefs, mutatesConfig, mutatesRunState},
	"run finish":      {mutatesWorktree, mutatesFilesystem, mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesConfig, mutatesRunState},
	"stash list":      nil,
	"stash apply":     {mutatesWorktree},
	"stash pop":       {mutatesWorktree, mutatesRefs},
	"stash save":      {mutatesWorktree, mutatesRefs},
	"tag list":        nil,
	"tag status":      nil,
	"tag auto":        {mutatesRefs},
	"tag create":      {mutatesRefs},
	"tag push":        {mutatesRemote},
	"worktree list":   nil,
	"worktree add":    {mutatesFilesystem, mutatesRefs, mutatesConfig},
	"worktree remove": {mutatesFilesystem},
	"worktree sync":   {mutatesWorktree, mutatesRefs, mutatesTrackingRefs},

	"workspace validate":        nil,
	"workspace list":            nil,
	"workspace status":          {mutatesTrackingRefs, mutatesFilesystem},
	"workspace add":             {mutatesConfig},
	"workspace init":            {mutatesConfig},
	"workspace generate-config": {mutatesConfig},
	"workspace sync":            {mutatesFilesystem, mutatesWorktree, mutatesRefs, mutatesTrackingRefs, mutatesRemote, mutatesConfig, mutatesArbitrary},
}

// declaredEffect reports the effect and mutation targets for cmd. ok is false
// when cmd has no declaration.
func declaredEffect(cmd *cobra.Command) (effect string, mutates []string, ok bool) {
	targets, ok := commandEffects[commandKey(cmd)]
	if !ok {
		return effectUndeclared, nil, false
	}
	if len(targets) == 0 {
		return effectReadOnly, nil, true
	}
	return effectMutating, targets, true
}

// commandKey is the command path without the root name.
func commandKey(cmd *cobra.Command) string {
	path := cmd.CommandPath()
	if i := strings.IndexByte(path, ' '); i >= 0 {
		return path[i+1:]
	}
	return ""
}

// effectSummary is the one-line form shown in help: "read-only",
// "mutating (refs, remote)", or "undeclared".
func effectSummary(cmd *cobra.Command) string {
	effect, mutates, _ := declaredEffect(cmd)
	if effect != effectMutating {
		return effect
	}
	return effect + " (" + strings.Join(mutates, ", ") + ")"
}
