# Detached task synchronization provider

The provider exposes two versioned capabilities. A caller probes each name
and pins the executable it will invoke.

| Capability              | Command              | Responsibility                                                        |
| ----------------------- | -------------------- | --------------------------------------------------------------------- |
| `task-sync-recovery-v1` | `task-sync-recovery` | Prepare a private candidate or manage a detached conflict             |
| `task-sync-apply-v2`    | `task-sync-apply-v2` | Apply a prepared candidate while the caller holds the execution lease |

## Preparation and conflict recovery

Send one UTF-8 JSON line ending in LF and close stdin. The frame limit is
1 MiB, excluding LF. The request carries `protocol`, `operation` and
`binding`. The binding pins the control worktree, task worktree, common
directory, task branch, original task HEAD, source ref and source OID.
The decoder rejects unknown or duplicate fields, case aliases and trailing
data. See [request and response types](../internal/tasksync/recovery_wire.go)
and [operation dispatch](../internal/tasksync/recovery_provider.go).

- `prepare` replays the pinned task in a detached scratch worktree. A clean
  result creates a private `refs/gz-git/tasksync/<handle>` candidate. The
  caller can opt into preserving a conflict by supplying private scratch
  storage and allowed paths together. An initial request carries no checkpoint.
- `continue` and `cancel` require the recorded checkpoint, storage and allowed
  paths. The provider verifies the detached Git state and serializes operations
  on that checkpoint. Recovery leaves the original task branch and worktree
  unchanged and does not contact the remote.
- The caller passes an operation deadline with `--timeout`. The command
  bounds input and Git work together and has a separate bounded window for
  delivering the result. Exit 2 indicates request rejection before dispatch.
  Exit 3 indicates that a result could not be delivered. The caller preserves
  its reservation and reconciles possible local effects before retrying.
  Exit 0 means a response was delivered. Its `outcome` determines the Git
  result.

The separate v2 apply exchange accepts `--timeout` as the deadline for each
protocol exchange. Zero and negative durations are refused before the provider
reads stdin. The original task is updated only by apply. The calling
task runtime owns execution authority, compatibility checks, reservations,
receipts, verification and any later remote publication. The provider
contract does not activate an operational task-runtime command.
