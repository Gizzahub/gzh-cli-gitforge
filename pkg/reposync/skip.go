// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

// SettleSkip turns an action with StrategySkip into ActionSkip when targetPath
// already holds a git repository, so that previews, dry runs and the executor
// agree. Any other target keeps its action: a missing one is cloned, and one
// that cannot be used as a clone target fails in the executor.
func SettleSkip(action Action, targetPath string) Action {
	if action.Strategy != StrategySkip || (action.Type != ActionClone && action.Type != ActionUpdate) {
		return action
	}
	if _, isGitRepo, err := inspectTarget(targetPath); err != nil || !isGitRepo {
		return action
	}
	action.Type = ActionSkip
	action.Reason = "strategy skip: repository already exists"
	return action
}
