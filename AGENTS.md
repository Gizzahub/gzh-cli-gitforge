# gzh-cli-gitforge

## Product boundary

Read [Caller policy and Git execution](PRODUCT.md#caller-policy-and-git-execution)
before changing a command or library operation. In review, ask whether each new
refusal follows from the requested Git operation or from a workflow rule.
Implement workflow rules in the caller. Keep explicit Git constraints and
surface failures unchanged. Existing policy options below describe compatibility
behavior and do not set a precedent for new commands.

## Development workflow

Agents follow `gzh-cli-devbox:AGENTS.md#development-workflow` for the shared
board, worktree lifecycle and verification rules. Use this repository's
`.ce/task-runtime.yaml` and keep cards and receipts in the DevBox.
For documentation edits, check the diff and relevant links or configuration.
Retained roots only identify existing worktrees under the old layout.
Keep those worktrees in place.

- GitLab CI is not required to build, test, or contribute. GitHub Actions and
  server-side branch rules are separate and must still be respected where present.
- Preserve in-file locked regions. Do not change machine-global installed tools
  or unrelated repositories as part of this repository's workflow.

LLM-optimized guidance for gzh-cli-gitforge.

**Binary**: `gz-git` | **Module**: `github.com/gizzahub/gzh-cli-gitforge` | **Go**: 1.26+

## Verification sources

Consult the [CI declaration](dva.yml) for profile scope and budgets and
[quality targets](.make/quality.mk) for native verification and release checks.
Run `dva ci dev` for local feedback and `dva ci commit` on the staged tree.
Push uses dev by default. On develop delivery, confirm CE queued the landed
head and base for `dva ci integrate`. The native `make check` coverage,
including security checks, runs asynchronously after landing. Record pending
or failing checks and require successful full verification before promotion.
See [verification stages](docs/dev-verification.md).

## Absolute Rules

**DO**: Use `gzh-cli-core` for utilities · Read `cmd/AGENTS_COMMON.md` before modifying · Sanitize all git inputs · 80%+ test coverage for core logic

**DON'T**: Use `sh -c` (command injection) · Concatenate user input into commands · Log credentials · Promote unverified changes

## Main Commands

| Command                 | Description                                                                                                                                                                     |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **`sync` / `s`**        | **Smart sync: auto-init + sync (most used)**                                                                                                                                    |
| `clone`                 | Parallel clone (--url, --file, -c config)                                                                                                                                       |
| `status`                | Health check (fetch + divergence + recommend)                                                                                                                                   |
| `block`                 | Run a command as a block: `status` inside it fetches once (max 5 min)                                                                                                           |
| `fetch` / `pull`        | Fetch/pull all repos                                                                                                                                                            |
| `push`                  | Push all repos (refspec: `develop:master`)                                                                                                                                      |
| `commit`                | Commit all dirty repos (use `--messages-json` for inline message maps)                                                                                                          |
| `handoff check`         | Can I walk away? Reports work that exists only here                                                                                                                             |
| `handoff end`           | Commit + push all movable work (screens for secrets)                                                                                                                            |
| `handoff start`         | Pull --rebase + prune all repos on arrival                                                                                                                                      |
| `branch name`           | Build a task's branch name for this device/agent                                                                                                                                |
| `cleanup branch`        | Merged/stale/gone/superseded/non-canonical. Bots: `--bots --merged --remote` or `--bots --superseded --remote`. Audit `REMOTE_BOT_BRANCH_*` via `info --audit` (Autofix false). |
| `forge from`            | Sync from GitHub/GitLab/Gitea org                                                                                                                                               |
| `forge config generate` | Generate config from Forge API                                                                                                                                                  |
| `workspace init`        | Scan directory → generate config                                                                                                                                                |
| `workspace sync`        | Clone/update from config (detailed preview)                                                                                                                                     |
| `config profile`        | Profile management (create/use/list)                                                                                                                                            |
| `config recommended`    | Audit/apply git settings for multi-device work (`--apply`)                                                                                                                      |
| `doctor`                | Diagnose system, config, auth, forge health                                                                                                                                     |

## Configuration System

**5-Layer Precedence** (highest → lowest):

1. Command flags (`--provider gitlab`)
1. Project config (`.gz-git.yaml`)
1. Active profile (`<config-dir>/profiles/{active}.yaml`)
1. Global config (`<config-dir>/config.yaml`)
1. Built-in defaults

> `<config-dir>` is the gz-git config directory: `os.UserConfigDir()/gz-git` (macOS `~/Library/Application Support/gz-git`, Linux `${XDG_CONFIG_HOME:-~/.config}/gz-git`, Windows `%AppData%\gz-git`). See [config-guide](docs/.claude-context/config-guide.md).

**Two formats**: `repositories` array (simple) or `workspaces` map (hierarchical)

**Branch config**: `defaultBranch: develop,master` — tries in order, falls back to repo default

```bash
gz-git config init && gz-git config profile create work && gz-git config profile use work
gz-git config show --effective    # Show effective config
```

Details: [config-guide.md](docs/.claude-context/config-guide.md)

## Core Design: Bulk-First

Bulk operations use [repository defaults](pkg/repository/defaults.go).
See [bulk defaults](docs/.claude-context/common-tasks.md#core-design-bulk-first-defaults).

**Common flags**: `-d/--scan-depth` · `-j/--parallel` · `-n/--dry-run` · `--include/--exclude` · `-o/--output` (text|json|yaml) · `--llm` · `--json`

Use the [output policy](docs/commands/README.md#output-formats) for new commands.
Register each command with core and check the live tree in `TestOutputPoliciesOnRegisteredTree`.
For status queries, the agent default is compact summary JSON. Request `--json` for full detail.

## Sync & Workspace Usage

See [workspace commands](docs/.claude-context/common-tasks.md#workspace-commands).

## Handoff Usage (multi-device / multi-agent)

`sync` aligns the **set** of repositories against a config. `handoff` moves the **work
state** of the repositories already present — do not confuse the two.

```bash
gz-git handoff check              # verdict: SAFE TO LEAVE / NOT YET / BLOCKED (no network)
gz-git handoff end                # commit + push everything movable, before leaving
gz-git handoff end --dry-run      # what would be committed, and what the guard flags
gz-git handoff end --no-push      # checkpoint offline
gz-git handoff start              # pull --rebase + prune, on arrival
```

`handoff end` screens every repository before committing: credential filenames and
contents, files over 5 MiB, untracked build output missing from `.gitignore`. Flagged
repositories are held back, not committed — `--force` overrides. Stash entries are never
moved automatically; they are invisible to every other machine by design.

Because of that, `handoff check` reports their age. A stash older than a week is
`stranded` rather than `stashed`: it has outlived several handoff cycles without anyone
reaching for it. `gz-git doctor` warns about the same entries, and neither command
touches them — restoring a stash is a decision, not a cleanup.

## Forge Usage

```bash
gz-git forge from --provider gitlab --org mygroup --path ~/repos \
  --base-url https://gitlab.com --token $GITLAB_TOKEN

# Filter: --language go --min-stars 100 --last-push-within 30d
# Subgroups: --include-subgroups --subgroup-mode flat

gz-git forge config generate --provider gitlab --org devbox --output-file .gz-git.yaml
gz-git forge status -c sync.yaml --verbose
```

**Health symbols**: `✓` healthy · `⚠` warning · `✗` error · `⊘` unreachable

## Retiring a Non-Canonical Branch

`cleanup branch --non-canonical -r` removes the duplicate trunk a `--refspec develop:master`
sync leaves behind. It needs `branch.integrationBranch` in `.gz-git.yaml` and fails closed.
Authorization rules and examples →
[common-tasks.md](docs/.claude-context/common-tasks.md#retiring-a-non-canonical-branch)

## Push Policy, Identity, Branch Naming

- `push.policy` (`protected` · `forceMode` · `foreignWork`) gates `push` and `handoff end`; it is
  separate from `branch.protectedBranches`, which only guards deletion. `--refspec develop:master`
  is judged by its destination; `+develop:master` is refused unless `forceMode: allow`.
- `identity` (device/agent) is global config only — a project's `.gz-git.yaml` is committed and shared.
- `branch name` prints a task's branch name and creates nothing.

Keys, defaults and rationale → [config-guide.md](docs/.claude-context/config-guide.md#push-policy)

## Security (CRITICAL)

```go
// SAFE
cmd := exec.Command("git", "clone", url)

// DANGEROUS — NEVER
cmd := exec.Command("sh", "-c", "git clone "+url)
```

See [security-guide.md](docs/.claude-context/security-guide.md)

## Shared Library

```go
import (
    "github.com/gizzahub/gzh-cli-core/logger"
    "github.com/gizzahub/gzh-cli-core/errors"
    "github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)
// testutil.TempGitRepo(t) / testutil.TempGitRepoWithCommit(t)
```

## Context Docs

| Guide                                                       | Purpose                       |
| ----------------------------------------------------------- | ----------------------------- |
| [config-guide.md](docs/.claude-context/config-guide.md)     | Profiles, hierarchical config |
| [common-tasks.md](docs/.claude-context/common-tasks.md)     | Adding commands, testing      |
| [security-guide.md](docs/.claude-context/security-guide.md) | Input sanitization            |

**Read before modifying**: `cmd/AGENTS_COMMON.md` · `cmd/gz-git/AGENTS.md`

## Common Mistakes

1. **Not sanitizing git inputs** → Use `internal/gitcmd`
1. **Shell execution** → Use `exec.Command("git", args...)`
1. **Logging credentials** → Strip URLs before logging

## Git Commit Format

```
{type}({scope}): {description}
```

**Types**: feat, fix, docs, refactor, test, chore | **Scope**: REQUIRED
