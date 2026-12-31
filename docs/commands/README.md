# gz-git Command Reference

Curated reference and workflow guide for `gz-git`.
For the authoritative list of flags and defaults, use:

```bash
gz-git --help
gz-git <command> --help
```

## Integrate

`gz-git integrate` runs no repository code: its git checks alone decide
readiness. [Removed gate declarations](integrate-prepare-profile.md) lists the
removed make gate and readiness contract (`contract-v1`) keys and their load
error.

[Controller-config integration](integrate-controller-config.md) is the
explicit devbox-only policy path that binds branch and reclaim policy from a
controller file.

[Integrate capabilities](integrate-capabilities.md) documents the
`gz-git.integrate-capabilities/v1` document a task runtime reads instead of
parsing help text.

[Integrate without fetching](integrate-no-fetch.md) documents the fail-closed
`--no-fetch` finish step on `integrate run`.

[Release promotion](integrate-release.md) explains how `--release` judges a
remote-tracking integration ref as the source, and which committed
`branch.integrationBranch` gates a release and an ordinary integration.

[Pinning the approved source and target](integrate-expect-source.md) documents
`--source` and the pinned `--target <ref>@<sha>` form with their dedicated
exit code 4.

[통합 영수증과 cleanup-only 복구](integrate-cleanup-retry.md)는 v2 영수증,
v1 조회 전용 호환성과 잔여 자원 보존·완료 판정을 설명한다.

[Reclaiming declared workspace clones](integrate-reclaim-workspace-clones.md)
explains when `integrate run` may delete clones that `gz-git sync` left in
the task worktree.

[Integration resource scope](integrate-resources.md) documents how concurrent
runs on one target are refused instead of awaited, and the fail-fast task fence.

## 새 저장소 초기 준비

[Forge bootstrap](forge-bootstrap.md)는 GitLab 프로젝트를 관찰한 계획을 승인한 뒤
고정된 템플릿 또는 최초 시드에서 독립 저장소를 만든다. 인증 원점, CE 초기
준비 경계, 영수증과 실패 후 재개 계약을 함께 설명한다.

## Global Flags

| Flag        | Short | Description               |
| ----------- | ----- | ------------------------- |
| `--quiet`   | `-q`  | Suppress non-error output |
| `--verbose` | `-v`  | Show detailed output      |
| `--help`    | `-h`  | Show command help         |
| `--version` |       | Show version              |

## Bulk-First Model

Most day-to-day commands are **bulk commands**: they scan a directory for Git repositories and run the operation in parallel.

### Common Bulk Flags

| Flag           | Short | Description                                        | Default |
| -------------- | ----- | -------------------------------------------------- | ------- |
| `--scan-depth` | `-d`  | Directory depth to scan for repositories           | `1`     |
| `--parallel`   | `-j`  | Number of parallel operations                      | `10`    |
| `--dry-run`    | `-n`  | Preview without executing                          | `false` |
| `--recursive`  | `-r`  | Recursively include nested repos and submodules    | `false` |
| `--include`    |       | Include repositories whose relative path matches   |         |
| `--exclude`    |       | Exclude repositories whose relative path matches   |         |
| `--select`     |       | `all` (every scanned repo) or `listed`             | `all`   |
| `--repo`       |       | With `--select listed`: one repo (repeatable)      |         |
| `--repos-from` |       | With `--select listed`: path list file (`-` stdin) |         |
| `--format`     | `-f`  | Output format: `text`, `json`, `yaml`              | `text`  |
| `--watch`      |       | Run continuously at intervals                      | `false` |
| `--interval`   |       | Interval when watching                             | `5m`    |

`--include` and `--exclude` (and `defaults.scan.exclude`) match the repository
path relative to the scan directory, slash separated, with `.` for the scan
directory itself. `^api$` selects exactly the `api` repository; before 0.16.0
the patterns matched the absolute path, so a parent directory name could match
every repository.

### Repository Selection

Every bulk command except `clone` and `handoff start/end` takes the same
selection flags, so `pull`, `fetch`, `status`, `diff` and `commit` can be pointed
at the same set of repositories.

- `--select all` (default): every repository the scan finds.
- `--select listed`: only declared repositories. The universe is the
  `workspaces` of the nearest `.gz-git.yaml`: a git workspace is one
  repository, a forge or config workspace selects every repository under its
  path, and `selfSync.enabled` declares the config directory itself (`.`).
  `--repo` / `--repos-from` narrow that universe; an entry that is not declared
  is an error, not an implicit addition. Without workspaces in the config, the
  `--repo` / `--repos-from` entries alone are the list.

A listed run is all-or-nothing: an undeclared entry, a declared repository that
is not on disk, an exact repository that `--include`/`--exclude` drops, or a
workspace directory they empty stops the run with exit code 1 before any
repository is touched. Inside a forge or config workspace the filters (including
`defaults.scan.exclude`) still narrow the repositories under it. A config that
declares workspaces, but none under the scan directory, is refused too.

```bash
gz-git pull --select listed                       # every declared workspace
gz-git commit --select listed --repo api -m 'api:fix: retry'
printf 'api\nweb\n' | gz-git status --select listed --repos-from -
```

### Output formats

Single-document commands accept `-o/--output` and `-f/--format` with
`text`, `json` or `yaml`. Output selection is local to the command.

| Option                           | Result                |
| -------------------------------- | --------------------- |
| `--json`                         | Full, indented JSON   |
| `--json --compact`               | Full, one-line JSON   |
| `--summary`                      | Indented summary JSON |
| `--llm` or `--summary --compact` | One-line summary JSON |

`--json --llm` selects full, indented JSON. `--full` and `--pretty` override
the corresponding preset axis. Conflicting selections fail before execution.
Summaries preserve all fields when a command has no separate projection. See
the [status report](agent-interface.md) for the reduced status fields.

Automatic selection applies to `status`, `info`, `diff`, `worktree list`,
`version`, `doctor`, history reports, `workspace list` and workspace and forge
status. Explicit options take precedence over `GZH_OUTPUT` (text, json, llm or
yaml), then agent detection by `CODEX_THREAD_ID`, `CLAUDECODE=1` or a supported
`AI_AGENT`. Other commands use their own default. `--quiet` cannot be combined
with `--verbose` or `--debug`. Use `--output text` when a script expects text.

For short human tables use `--compact-table`. The old `--format llm` produced
labelled text. Use `--llm` for JSON. Use `--messages-json` for commit message
input, `--output-file` for config or plan paths, `--full-config` for generated
config fields and `--force` for operations that used `-f`. Use `--export-format`
for CSV and Markdown history exports. The root's Markdown reference uses
`--help-format llm`. Text-only commands, interactive prompts and wire protocols
have their own help. `integrate` keeps its existing `--json` wire format. Both
`watch` and bulk `--watch` emit one JSON line per event in machine mode.
They reject YAML and explicit `--pretty`. Review a dry run before bulk deletion.
Machine output requires explicit `--yes` for `clean --force` (including
`--watch`) and bulk `cleanup branch --force`, even on a terminal. Commands that delegate to Git or another
process leave arguments after `--` with that process.

## Core Operations (Bulk)

### status

Scan repositories and show working tree + ahead/behind summary.

```bash
gz-git status [directory] [flags]
gz-git status -d 2 ~/projects
gz-git status --compact-table ~/projects
gz-git status --watch --interval 30s -d 2 ~/projects
```

### block

Run a command as a block in which `status` fetches each repository once and
reuses the result, for at most 5 minutes. See [block](block.md).

```bash
gz-git block -- zsh   # ends with exit
gz-git block -- sh -c 'gz-git status ~/work; gz-git status ~/work --format json'
```

### fetch

Fetch updates without touching your working tree.

```bash
gz-git fetch [directory] [flags]
gz-git fetch -d 2 ~/projects
gz-git fetch --all-remotes ~/projects
gz-git fetch --prune --tags ~/projects
gz-git fetch --watch --interval 1m -d 2 ~/projects
```

### pull

Fetch + integrate changes (merge/rebase/ff-only).

```bash
gz-git pull [directory] [flags]
gz-git pull -d 2 ~/projects
gz-git pull --strategy rebase ~/projects
gz-git pull --strategy ff-only ~/projects
gz-git pull --stash --prune --tags ~/projects
```

### push

Push commits to remotes.

```bash
gz-git push [directory] [flags]
gz-git push -d 2 ~/projects
gz-git push --set-upstream ~/projects
gz-git push --tags ~/projects
gz-git push --remote origin --remote backup --refspec develop:master ~/projects
gz-git push --all-remotes --ignore-dirty ~/projects
```

### update

Update repositories from remote using `git pull --rebase` (safe defaults).

```bash
gz-git update [directory] [flags]
gz-git update -d 2 ~/projects
gz-git update --no-fetch ~/projects
gz-git update --watch --interval 5m -d 2 ~/projects
gz-git update --sync-base -d 2 ~/projects
gz-git update --sync-base --create-missing-base -d 2 ~/projects
```

`--sync-base` also fast-forwards each repository's local base ref (the one
`info` reports `BASE` against) without checking it out. A base that diverged
from its remote is moved only when every commit it would move off is reachable
from some remote-tracking ref; otherwise it is reported and left alone. A base
anything has checked out — this worktree or a linked one — is always left alone.
When a diverged base is moved, its previous tip is parked at
`refs/gz-git/base-backup/<base>` first.

Statuses are distinct on purpose: `base-blocked` is a verdict you clear by
pushing the commits, `base-failed` means the sync could not run and there is
nothing to push. A repository with no commits yet is skipped silently. Neither
affects the exit code.

`--create-missing-base` additionally creates the base branch in repositories
that have none, and requires `--sync-base`. See
[troubleshooting](../user/guides/troubleshooting.md#why-base-is-often-large).

### diff

Show diffs across repositories with uncommitted changes.

```bash
gz-git diff [directory] [flags]
gz-git diff -d 2 ~/projects
gz-git diff --staged ~/projects
gz-git diff --include-untracked --context 5 ~/projects
gz-git diff --no-content --compact-table ~/projects
```

Each repository is named by its path relative to the scan directory, slash
separated, with `.` for the scan directory itself; `commit` uses the same
names, so a diff result's `path` is a valid commit message key. In JSON output
`truncated` is always present: `true` means the diff is incomplete because of
the size limit, either `diff_content` was cut or an untracked file was left out
(see `omitted_files`). The JSON summary retains the same truncation markers. A nested repository that is not a submodule is left
out of the diff, as `commit` leaves it out, and is named in every format
(`nested_repos` in JSON and llm, a "left out nested repository" line or list
in text), even when the repository holding it is otherwise clean; a run whose
only finding is such a repository is not reported as all clean.

## Commit (Bulk)

### commit

Scan repositories and commit changes in parallel.
Default is **preview**; use `--yes` to actually commit.

```bash
gz-git commit [directory] [flags]

# Preview
gz-git commit --dry-run -d 2 ~/projects

# Apply
gz-git commit --yes -d 2 ~/projects

# Same message for all repos
gz-git commit --all "chore: sync all repos" --yes -d 2 ~/projects

# Per-repo messages (format: repo:message)
gz-git commit -m "frontend:feat: add login" -m "backend:fix: handle null" --yes -d 2 ~/projects

# Load per-repo messages via pipe (JSON or YAML)
cat /tmp/messages.json | gz-git commit --yes -d 2 ~/projects

# Load per-repo messages from a file ("-" reads stdin)
gz-git commit --file messages.yaml --yes -d 2 ~/projects

# Commit only what is already staged
gz-git commit --stage staged --file messages.json --yes
```

| Flag                           | Description                                                                                                                                                                                                     |
| ------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--stage all\|tracked\|staged` | What each commit records: `all` (default) stages every change like `git add -A`, `tracked` stages tracked files only like `git add -u`, `staged` commits the index as it is. The preview counts the same scope. |
| `--file <path\|->`             | Read the per-repo message map (JSON or YAML) from a file or stdin. An empty or null map is an error.                                                                                                            |
| `--auto-message`               | With a message map, generate a message for each dirty repository the map leaves out instead of refusing.                                                                                                        |

**Message maps.** At most one of `--file`, `--messages-json` and `--yaml` may be given;
piped stdin is read only when none of them is. `-m repo:message` entries are
laid over the map. A key is the repository path relative to the scan directory
(`group/api`), its last segment (`api`), or its absolute path; the scan
directory itself is `.` (its directory name is still accepted). Results show
the same relative path, so a key can be copied from a preview.

A message map is a statement of what each commit records, so it must cover the
run: a key that matches no repository with changes, or a dirty repository with
no message, stops the run before anything is committed. Pass `--auto-message`
to fill the gaps with generated messages. `--all` and `--edit` give every
repository a message and are not subject to the coverage check.

**Nested repositories.** An untracked directory that holds another git
repository (and is not a submodule) is never staged: `git add -A` would record
it as a bare gitlink that no clone can check out. The result lists it under
`nested_repos` (JSON) or as `left out nested repository` (text); commit it as a
repository of its own.

## Branch & Conflict

### branch list (Bulk)

List branches across repositories.

```bash
gz-git branch list [directory] [flags]
gz-git branch list -a -d 2 ~/projects
gz-git branch list --include "gzh-cli.*" ~/projects
```

### switch (Bulk)

Switch branches across repositories.

```bash
gz-git switch <branch> [directory] [flags]
gz-git switch develop -d 2 ~/projects
gz-git switch feature/new --create -d 2 ~/projects
gz-git switch main --dry-run -d 2 ~/projects
gz-git switch main --force -d 2 ~/projects

# Each repo on master or main moves to the branch.integrationBranch it declares
gz-git switch --primary --from master,main -d 2 ~/projects
```

### conflict detect (Single repo)

Detect potential conflicts between branches without modifying the working tree.

```bash
gz-git conflict detect <source> <target> [flags]
gz-git conflict detect feature/new-feature main
```

## Cleanup

### cleanup branch

Clean up merged, stale, or gone branches. **Dry-run is the default**; use `--force` to delete.

```bash
gz-git cleanup branch [directory] [flags]
gz-git cleanup branch --merged                 # single repo (cwd)
gz-git cleanup branch --stale --stale-days 30  # single repo (cwd)
gz-git cleanup branch --merged --force .       # bulk mode
gz-git cleanup branch --merged --remote --force -d 2 ~/projects
gz-git cleanup branch --bots --merged --remote --format json .
gz-git cleanup branch --bots --superseded --remote --format json .
gz-git cleanup branch --bots --merged --remote --force --yes .
```

On this command `-r` is `--remote`; nested repos use `--recursive` (no short flag). `--bots` limits to `dependabot/` `renovate/` `github-actions/`. `--merged --remote` without `--bots` deletes every merged remote. `--superseded` only considers bot names (version already caught up; Autofix false). Dry-run until `--force`; bulk non-interactive delete also needs `--yes`. Audit codes: `REMOTE_BOT_BRANCH_RECLAIMABLE`, `REMOTE_BOT_BRANCH_SUPERSEDED`, `REMOTE_BOT_BRANCH_PENDING`.

## Clone (Bulk)

### clone

Bulk clone one or more repositories via `--url` (repeatable) or `--file`.

```bash
gz-git clone [directory] [flags]

# Clone into current directory
gz-git clone --url https://github.com/user/repo1.git --url https://github.com/user/repo2.git

# Clone into a target directory
gz-git clone ~/projects --url https://github.com/user/repo.git

# Clone from a file (one URL per line)
gz-git clone --file repos.txt

# Pull existing repositories instead of skipping
gz-git clone --update --file repos.txt
```

## Monitoring

### watch

Monitor repositories for changes in real-time.

```bash
gz-git watch [paths...] [flags]
gz-git watch
gz-git watch /path/to/repo1 /path/to/repo2
gz-git watch --interval 5s --compact-table
```

More details: [docs/commands/watch.md](watch.md).

## Forge (Sync / Config)

### forge from

Sync repositories from a forge provider (GitHub, GitLab, Gitea).

```bash
gz-git forge from --provider github --org myorg --path ./repos --token $GITHUB_TOKEN
gz-git forge from --provider gitlab --org mygroup --path ./repos --base-url https://gitlab.company.com
```

### forge config generate

Generate a workspace config from a forge provider (GitHub, GitLab, Gitea).

```bash
gz-git forge config generate --provider gitlab --org mygroup --output-file .gz-git.yaml
gz-git workspace sync
```

## Stash

```bash
gz-git stash save [directory] -m "WIP: before refactor"
gz-git stash list [directory]
gz-git stash pop [directory]
```

## Tags

```bash
gz-git tag list [directory]
gz-git tag status [directory]
gz-git tag create v1.0.0 [directory] -m "Release 1.0.0"
gz-git tag auto [directory] --bump=patch   # the one repository in directory, not a scan
gz-git tag push v1.0.0 [directory]     # one tag; fails for a repository without it
gz-git tag push --all [directory]      # every tag
```

Without a directory, `create` and `push` act on the current repository and take
the same `--dry-run` and `--format`. A dry run checks the tag locally and does
not contact the remote. `push` sends only tags, never a branch of the same name.

## Info (Bulk)

### info

One row per repository: branch, divergence, working-tree state, remotes and
stray branches. Bulk like the rest — `-d/--scan-depth` applies.

```bash
gz-git info                       # current directory, depth 1
gz-git info -d 3 ~/projects       # scan 3 levels deep
gz-git info --hide-empty             # drop columns nothing has anything to report in
gz-git info --details                # per-repository detail block instead of the table
gz-git info --audit               # machine-readable branch audit (JSON)
```

#### Two divergence axes

`BRANCH` and `BASE` both render as `↑ahead ↓behind`, but they compare against
different refs. Reading one as the other is the usual source of "`info` says I
have unpushed commits but `push` says up-to-date":

| Column   | Compares HEAD against                        | Moved by           |
| -------- | -------------------------------------------- | ------------------ |
| `BRANCH` | its upstream (`@{upstream}`)                 | `push` / `pull`    |
| `BASE`   | the **local** base branch (`master`, `main`) | `merge` / `rebase` |

A legend under the summary line names both. `push` acts on the `BRANCH` axis
only, so a repository with a blank `BRANCH` and a large `BASE` is genuinely
up-to-date with its remote. The base is a local ref that `gz-git` never moves —
a stale local `master` inflates the column on its own. Base resolution order:
`branch.defaultBranch` candidates from config, first that exists locally, else
`main`, `master`, `develop`, `development`.

Other columns: `WT` linked worktrees · `DIRTY` as `+staged ~unstaged ?untracked`
(or `REBASING` / `MERGING` / `conflict:N`, which outrank the counts) · `REMOTE`
· `OTHER BRANCHES` · `REMOTE ONLY`. Row markers: `🔸` needs attention, `🔻`
blocked (mid-rebase/merge, conflicts, or a scan error).

See [troubleshooting](../user/guides/troubleshooting.md) for the diagnostic
recipes.

## History (Single repo)

### history

```bash
gz-git history stats --since "1 month ago"
gz-git history contributors --top 10
gz-git history file README.md --follow
gz-git history blame README.md
```

## Diagnostics

### doctor

Check system dependencies, config integrity, authentication, and forge connectivity.

```bash
gz-git doctor                # Run all checks
gz-git doctor -v             # Verbose (per-profile details)
gz-git doctor --skip-forge   # Skip forge API connectivity checks
gz-git doctor --format json  # Machine-readable output
```

## Misc

```bash
gz-git version --short
gz-git completion zsh > _gz-git
```
