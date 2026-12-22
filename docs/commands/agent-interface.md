# Agent interface scope

The `agent_interface` declaration in `engineering.json` covers one query:

```bash
gz-git status [directory] --skip-fetch --format json
gz-git status [directory] --skip-fetch --format llm
```

It reports the state of the repositories the scan finds. Find the command and its
options with `gz-git --help` and `gz-git status --help`.

`tests/e2e/status_agent_interface_test.go` checks this contract against the built
binary. Add a statement about the command here only together with a case there.

## What the scan covers

The scan checks the directory itself and its direct children. `--scan-depth N`
goes deeper. Configuration and built-in rules can leave repositories out, and the
result does not list them. An absent repository is therefore not proof that it
does not exist.

## Effects

With `--skip-fetch` the command does not fetch and changes no ref. In a partial
clone, a repository whose status needs a missing object is reported as `error`;
the object is not downloaded. This needs Git 2.45 or later: an older Git ignores
the setting and may contact the remote.

`status` without `--skip-fetch` fetches, so it is outside this scope.

## Reading the result

The result goes to stdout and diagnostics go to stderr, also with `--verbose`.
`--quiet` does not suppress the result.

| Exit code | Meaning                                                 | stdout |
| --------- | ------------------------------------------------------- | ------ |
| 0         | The query ran and no repository is in the `error` state | result |
| 1         | Invalid option, unreadable directory, or a failed scan  | empty  |
| 2         | The query ran and at least one repository is in `error` | result |

Exit code 0 does not mean every repository is healthy, so read the counts:

- `summary` holds `healthy`, `warning`, `error`, `unreachable` and `total`. The
  four states add up to `total`, which equals `total_repositories`.
- `warning` includes a branch that is behind its upstream.
- `error` includes a conflict, uncommitted changes on a branch that is behind its
  upstream, and a working tree whose status could not be read.
- `repositories` has one entry per repository found. Match entries by `path`, which
  is absolute, and do not rely on their order.
- `network_status: ok` is not evidence that a remote is reachable, because no
  remote was checked. Ahead and behind counts come from the last fetch.

## The `llm` format

`llm` prints the result as plain text with upper-case labels and leaves out zero
counts. A missing `ERROR` count means no repository is in the `error` state. No
repositories at all is `RESULT: none` with exit code 0.

Use `json` when a program parses the result.

## Outside this scope

`--watch`, the `default` and `compact` formats, `status` without `--skip-fetch`,
and every other command.
