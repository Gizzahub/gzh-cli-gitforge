# Product Goals (No-PRD)

**Project**: gzh-cli-gitforge
**Doc Type**: Goals + Constraints + Quality Gates
**Status**: Active
**Last Updated**: 2026-12-28

______________________________________________________________________

## 1) Product Intent

gzh-cli-gitforge provides a Git-focused CLI and Go library that:

- speeds up common Git workflows,
- applies commit formats selected by the caller,
- enables parallel worktree workflows,
- and offers repo sync for Git forge providers.

This document replaces a full PRD. It defines goals, non-goals, guardrails,
and release quality gates.

### Caller policy and Git execution

**The caller decides whether an operation is allowed. gz-git executes the
requested Git operation and reports what happened.** This boundary applies to
both the CLI and the Go library.

- Before calling gz-git, the caller verifies authorization, selects the repository
  and refs, and checks its branch, review, CI and release policies. The caller
  also owns first-time setup, recovery decisions and the final workflow outcome.
- gz-git checks that it can perform the exact operation requested. It validates
  arguments, respects explicit Git constraints and reports Git errors, hook
  refusals and remote rejections. It must not infer permission, pick a different
  target or retry with weaker constraints.
- After execution, the caller reconciles uncertain results against the remote
  before deciding whether to retry. A successful Git command alone does not
  approve a release or complete a task.

For example, given an expected old commit and a requested fast-forward,
gz-git reports a mismatch if the ref has moved. Whether the new commit passed
review is the caller's decision. A missing workflow declaration must not become
a new reason to reject a fully specified Git operation.

Existing commands with policy checks retain their documented behavior until
their callers take over those checks through an explicit compatibility change.
Do not extend those checks to new operations.

**Detailed Documentation**: See [docs/00-product/](docs/00-product/) for comprehensive product documentation.

| Document                                             | Description                         |
| ---------------------------------------------------- | ----------------------------------- |
| [Vision](docs/00-product/01-vision.md)               | Why this project exists, anti-goals |
| [Principles](docs/00-product/02-principles.md)       | Core values and trade-offs          |
| [Problem Space](docs/00-product/03-problem-space.md) | Target users and pain points        |
| [Scope](docs/00-product/04-scope.md)                 | What's in/out of scope              |
| [Metrics](docs/00-product/05-metrics.md)             | Success criteria and measurement    |
| [Roadmap](docs/00-product/06-roadmap.md)             | Phases and milestones               |

______________________________________________________________________

## 2) Goals (Measurable Targets)

G1. **Reduce Git operation time by 30%**

- Target: common ops (status/commit/branch/merge) p95 < 100ms

G2. **Commit message consistency**

- Target: >= 90% of commits follow a configured template or conventional format

G3. **Parallel workflow adoption**

- Target: >= 50% of active users use worktrees or multi-repo bulk commands weekly

G4. **Library adoption**

- Target: gzh-cli uses this library for 100% of Git operations

G5. **Repo sync reliability**

- Target: >= 99% success rate for org/user sync runs in typical networks

______________________________________________________________________

## 3) Non-Goals (Explicitly Out of Scope)

- No GUI or web interface
- No self-hosted Git server or repository hosting
- No IDE plugins (VS Code/JetBrains/etc.)
- No Git hooks manager bundled by default
- No built-in CI/CD system (only CLI output for automation)
- No advanced TUI until explicitly approved

______________________________________________________________________

## 4) Guardrails and Technical Constraints

**Architecture**

- Library-first: core logic lives in `pkg/*` and is reusable
- CLI in `cmd/` is thin; it should delegate to library packages
- Git CLI is the source of truth (no go-git as the primary engine)
- All operations accept `context.Context` for cancellation/timeouts

**Dependency Boundaries**

- `pkg/` should avoid CLI framework dependencies
- Exception: `pkg/reposynccli` is allowed as a shared CLI adapter only

**Compatibility**

- Go 1.26+ (align with `go.mod`)
- Git 2.30+ on Linux/macOS/Windows (amd64/arm64)

**Safety**

- Destructive operations require explicit flags or dry-run
- Callers enforce protected-branch policy. Preserve existing push safeguards during migration.
- Inputs must be sanitized before Git CLI execution

**Documentation**

- Public APIs must be GoDoc documented
- CLI usage examples must match actual flags and behavior

______________________________________________________________________

## 5) Quality Gates (Release Readiness)

These gates are requirements for a release, not statements of current
achievement. Measured status is tracked in
[Metrics](docs/00-product/05-metrics.md).

**Build and Lint**

- `make build` and `make quality` pass with no warnings

**Testing**

- Unit + integration + E2E test suites pass
- Coverage targets:
  - `internal/` >= 80%
  - `pkg/` >= 85%
  - `cmd/` >= 70% (or equivalent CLI integration coverage)

**Performance**

- 95% of common ops < 100ms
- 100% of common ops < 500ms

**Docs and Examples**

- CLI reference complete for all commands
- API reference covers all exported types/functions
- Migration notes for major version bumps

**Integration**

- gzh-cli integration complete and tested

______________________________________________________________________

## 6) Decision Rules

- New features must map to at least one goal or be explicitly approved
- Anything that violates guardrails requires a documented exception
- Release is blocked if quality gates are not met

______________________________________________________________________

**End of Document**
