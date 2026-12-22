// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/integrate"
)

var (
	integrateRunTarget                string
	integrateRunDirectToDefault       bool
	integrateRunRelease               bool
	integrateRunReleaseCandidate      bool
	integrateRunHotfix                bool
	integrateRunControllerConfig      string
	integrateRunNoFetch               bool
	integrateRunSource                string
	integrateRunRecord                string
	integrateRunOwner                 string
	integrateRunPushDeadline          string
	integrateRunDeferRemoteReclaim    bool
	integrateRunReportTargetWorktrees bool
	integrateRunJSON                  bool
)

var integrateRunCmd = &cobra.Command{
	Use:   "run [branch]",
	Short: "Fast-forward integrate and reclaim the task branch",
	Long: cliutil.QuickStartHelp(`  # Integrate the current branch
  gz-git integrate run

  # Required when no integration branch can be resolved
  gz-git integrate run --target origin/main --direct-to-default

  # Durable evidence for an external task runtime (ADR-0161 arguments):
  # the pinned pair, the record and the owner together, or none of them
  gz-git integrate run dev/claude/mbp/feat/x --source <full-sha> \
    --target master@<full-sha> --record run-42@g7 \
    --owner claude/mbp/agent --json

--hotfix lands a task branch on the default branch without a release while the
repository keeps a separate integration branch. It requires --source, --record,
--owner and a pinned --target <default branch>@<sha>, and refuses --release,
--direct-to-default, --controller-config and --no-fetch. The default branch
must commit the declaration that gates it, at the pinned commit. The source
must be a local task branch that carries no unreleased commit of a declared
integration branch on the remote (cherry-pick instead) and leaves
integrationBranch unchanged. Any
violation pushes nothing. Bringing the hotfix back into the integration branch
is a separate step that this command does not perform. With --json the
document carries landing: "hotfix".

--release-candidate promotes the full commit named by --source when it is an
ancestor of origin's integration branch. It requires --release, --no-fetch,
and a full commit pin on --target. The source is checked at the push endpoint
just before the target push, and the target uses an exact lease. The server
must prevent integration-branch force updates and deletion while promotion is
in progress because the source read and target update are separate operations.

Reclaim only runs for names matching the repo-root taskPattern.
No declaration means reclaim nothing. Remote branch delete uses
--force-with-lease against the commit that just landed.
Run a bare integrate from a task-branch worktree, not from the target checkout.

The pinned target --target <ref>@<sha> accepts only a full SHA after the last
'@'; a hex suffix of 7 or more characters that is not a full SHA is refused as
truncated, and anything else stays a plain ref.

Execution context (--record, --owner, plus --source) records a durable
receipt under the Git common dir (gz-integrate/v1, receipt schema_version 2)
before the push: intent, then pushed, then the reclaim results. The identity
is immutable — reusing a record id with a different generation/owner/repo/
task/target, push endpoint or protections fails before pushing. Legacy v1
receipts are read-only. With --json, run prints the machine protocol document
(schema_version 1, snake_case: execution_id, generation,
owner{actor,host,kind}, task_sha, target_ref, source_pushed, receipt_phase,
worktree_removed, local_branch_removed, remote_branch_removed, reclaim_*,
exit_code, error).
resource_wait_duration_ms, validation_duration_ms, plan_duration_ms and
preparation_duration_ms stay in the document as explicit zeros: gz-git runs
no repository code, so nothing is admitted, validated or prepared.
check_duration_ms and reclaim_duration_ms are optional. Each is present
only when that call ran, including a call that finished in zero
milliseconds, and is omitted when the call did not run. A missing field
is not a zero. Neither value is added to integration_duration_ms.
Without an execution context, source_pushed and the three *_removed fields
report positive outcomes observed by this invocation; they do not create a
durable receipt or owner identity. With a receipt, its fields are authoritative.
False is not proof that an operation did not occur: positive evidence may be
unavailable. Verify actual Git/remote/filesystem state when reconciling a run.
Readiness refusal details are printed on stderr while JSON stdout remains
one protocol document.

SIGINT or SIGTERM before the intent boundary (the receipt, or the push
without an execution context) stops the run and exits 2 with "interrupted
before the target push". Past that boundary a signal is ignored and the push,
the local target step and reclaim finish; only the first signal is handled,
so a second one terminates gz-git at once.

After the target push, run fast-forwards the first worktree that has the
target branch checked out. That step runs the checkout's filters and hooks
and can be refused by its uncommitted files, which turns a pushed integration
into exit 3. --report-target-worktrees skips it: every checked-out target
worktree stays as it is, and the run reports each one in the human output
(TARGET WORKTREE current|lagging|unknown: <path> (<branch> at <head>), where
head is the first 12 characters of the checkout's HEAD) and, with --json, as
target_worktrees [{path, branch, head, state}] in the run document. When the
worktrees cannot be listed, no state line is printed: the human output is
TARGET WORKTREES error: <reason> and the document carries
target_worktrees_error in place of the list. A lagging worktree takes a
foreground fast-forward from whoever works in it: git -C <path> merge
--ff-only <integrated-sha>, run in a clean checkout so that a refusal is
seen in full. The flag changes nothing else: exit codes, the receipt and
reclaim are the same.

For a pinned integration with a durable execution record, --push-deadline
bounds preparation and the remote push. If a push times out, the recorded
intent remains available for recovery. The endpoint must confirm the candidate
SHA before a timed-out push can be reported successful. Recovery and local
reclaim may take additional time.

Engine: gz-git-integrate (Go)

Exit Codes:
  0  integrated (reclaim finished or intentionally skipped)
  1  not ready, or the integrate itself failed
  2  usage or execution error
  3  integrated, but reclaim did not finish
  4  --source or the pinned target: the approved commit pair changed; nothing was pushed`),
	Args: cobra.MaximumNArgs(1),
	RunE: runIntegrateRun,
}

func init() {
	integrateCmd.AddCommand(integrateRunCmd)
	integrateRunCmd.Flags().StringVar(&integrateRunTarget, "target", "", "integration target (required when none can be resolved)")
	integrateRunCmd.Flags().BoolVar(&integrateRunDirectToDefault, "direct-to-default", false, "allow targeting the default branch when no integration branch exists")
	integrateRunCmd.Flags().BoolVar(&integrateRunRelease, "release", false, "promote the integration branch onto the default branch")
	integrateRunCmd.Flags().BoolVar(&integrateRunReleaseCandidate, "release-candidate", false, "promote a pinned ancestor of the integration branch; requires --release, --source, pinned --target and --no-fetch")
	integrateRunCmd.Flags().BoolVar(&integrateRunHotfix, "hotfix", false, "land a task branch on the default branch without a release; requires --source, --record, --owner and a pinned --target")
	integrateRunCmd.Flags().StringVar(&integrateRunControllerConfig, "controller-config", "", "explicit devbox/controller config; never searched automatically")
	integrateRunCmd.Flags().BoolVar(&integrateRunNoFetch, "no-fetch", false, "integrate from local tracking refs without fetching; remote delete failures fail closed")
	integrateRunCmd.Flags().StringVar(&integrateRunSource, "source", "", "full commit SHA of the source to land; supplied together with --record and --owner, or not at all")
	integrateRunCmd.Flags().StringVar(&integrateRunRecord, "record", "", "durable-evidence record: <id>@<generation>")
	integrateRunCmd.Flags().StringVar(&integrateRunOwner, "owner", "", "execution owner: <actor>/<host>/<kind>")
	integrateRunCmd.Flags().StringVar(&integrateRunPushDeadline, "push-deadline", "", "RFC3339 deadline for the pinned integration write; requires --source, --record, --owner and a pinned --target")
	integrateRunCmd.Flags().BoolVar(&integrateRunDeferRemoteReclaim, "defer-remote-reclaim", false, "retain the exact remote task ref after a pinned integration; requires a durable execution record")
	integrateRunCmd.Flags().BoolVar(&integrateRunReportTargetWorktrees, "report-target-worktrees", false, "leave checked-out target worktrees untouched and report them instead of fast-forwarding the first one")
	integrateRunCmd.Flags().BoolVar(&integrateRunJSON, "json", false, "print the machine JSON protocol document instead of the human report")
}

// executionContextFromArgs enforces the all-or-nothing rule: any context
// field means every context field, the expected source included. A partial
// context is rejected before any check or mutation. The absent case is a
// zero value with supplied=false, never a nil pointer dressed as success.
func executionContextFromArgs(a integrateRunArgs) (execution integrate.ExecutionContext, supplied bool, err error) {
	supplied = a.ExecutionID != "" || a.Generation != "" ||
		a.OwnerActor != "" || a.OwnerHost != "" || a.OwnerKind != ""
	if !supplied {
		return integrate.ExecutionContext{}, false, nil
	}
	if a.ExecutionID == "" || a.Generation == "" || a.OwnerActor == "" ||
		a.OwnerHost == "" || a.OwnerKind == "" || a.ExpectSource == "" {
		return integrate.ExecutionContext{}, false, fmt.Errorf("--record, --owner and --source are supplied together or not at all")
	}
	execution = integrate.ExecutionContext{
		ExecutionID:  a.ExecutionID,
		Generation:   a.Generation,
		Owner:        integrate.OwnerIdentity{Actor: a.OwnerActor, Host: a.OwnerHost, Kind: a.OwnerKind},
		ExpectSource: a.ExpectSource,
	}
	return execution, true, nil
}

func runIntegrateRun(cmd *cobra.Command, args []string) error {
	printIntegrateProvenance(cmd)
	runArgs, err := integrateRunArgsFromFlags(cmd)
	if err != nil {
		return cliutil.NewExitError(2, err)
	}
	// A signal cancels the run before the intent boundary; integrate.Run
	// ignores it past that boundary.
	ctx, cancel := withInterruptCancel(cmdContext(cmd))
	defer cancel()
	dir, err := os.Getwd()
	if err != nil {
		return cliutil.NewExitError(cliutil.ExitToolError, err)
	}
	branch := ""
	if len(args) == 1 {
		branch = args[0]
	}
	execution, executionSupplied, err := executionContextFromArgs(runArgs)
	if err != nil {
		return cliutil.NewExitError(2, err)
	}
	var executionContext *integrate.ExecutionContext
	if executionSupplied {
		executionContext = &execution
	}

	report, err := integrate.Run(ctx, gitcmd.NewExecutor(), integrate.RunOptions{
		CheckOptions: integrate.CheckOptions{
			RepoPath:         dir,
			Branch:           branch,
			Target:           runArgs.Target,
			DirectToDefault:  integrateRunDirectToDefault,
			Release:          integrateRunRelease,
			ReleaseCandidate: integrateRunReleaseCandidate,
			Hotfix:           integrateRunHotfix,
			ControllerConfig: integrateRunControllerConfig,
			NoFetch:          integrateRunNoFetch,
			ExpectSource:     runArgs.ExpectSource,
			ExpectTarget:     runArgs.ExpectTarget,
		},
		Execution:             executionContext,
		PushDeadline:          runArgs.PushDeadline,
		DeferRemoteReclaim:    integrateRunDeferRemoteReclaim,
		ReportTargetWorktrees: integrateRunReportTargetWorktrees,
	})
	exit := integrate.RunExitCode(report, err)
	if err == nil && report != nil && report.Integrated && report.Reclaim.Incomplete() {
		err = fmt.Errorf("reclaim incomplete")
		exit = cliutil.ExitReclaimIncomplete
	}
	if !quiet {
		if integrateRunJSON {
			if report != nil && report.Check != nil && !report.Check.Ready {
				if _, printErr := fmt.Fprint(cmd.ErrOrStderr(), integrate.FormatCheck(report.Check)); printErr != nil {
					return cliutil.NewExitError(2, fmt.Errorf("write readiness failure diagnostics: %w", printErr))
				}
			}
			proto := integrate.BuildRunProtocol(report, err, exit)
			data, marshalErr := json.Marshal(proto)
			if marshalErr != nil {
				return cliutil.NewExitError(2, marshalErr)
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(data))
		} else if report != nil {
			fmt.Fprint(cmd.OutOrStdout(), integrate.FormatRun(report))
		}
	}
	return cliutil.NewExitError(exit, err)
}
