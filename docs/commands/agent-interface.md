# Agent interface scope

The `agent_interface` declaration in `engineering.json` covers one query:

```bash
gz-git status [directory] --skip-fetch --format json
gz-git status [directory] --skip-fetch --format llm
```

It reports the state of every repository found under the directory. Find the
command and its options with `gz-git --help` and `gz-git status --help`.

## Effects

With `--skip-fetch` the command contacts no remote and changes no commit, ref or
working-tree file. Git may refresh its own index cache while reading the status.
Without `--skip-fetch` it runs `git fetch --all --prune`, which updates and
removes remote-tracking refs; that form is outside this scope.

## Reading the result

The result goes to stdout. Diagnostics go to stderr. `--quiet` does not suppress
either format.

| Exit code | Meaning                                                 | stdout |
| --------- | ------------------------------------------------------- | ------ |
| 0         | The query ran and no repository is in the `error` state | result |
| 1         | Invalid option or directory, or the scan failed         | empty  |
| 2         | The query ran and at least one repository is in `error` | result |

Exit code 0 does not mean every repository is healthy. `warning` and
`unreachable` also return 0, so read the counts:

- `summary` holds `healthy`, `warning`, `error`, `unreachable` and `total`. The
  four states add up to `total`, which equals `total_repositories`.
- `unreachable` includes a repository that could not be opened. Its `error` field
  holds the cause.
- `repositories` lists every repository. Nothing is truncated, and the order is
  not stable between runs; match entries by `path`.
- `network_status` is `ok` under `--skip-fetch` because no remote was checked. It
  is not evidence that a remote is reachable. Ahead and behind counts come from
  the last fetch.

## The `llm` format

`llm` prints the same fields as plain text with upper-case labels, summary first.
It drops zero values and empty lists:

- An absent count under `SUMMARY` means 0. A missing `ERROR` means no repository
  is in the `error` state.
- No repositories at all is `RESULT: none` with exit code 0.

Use `json` when a program parses the result.

## Outside this scope

`--watch`, the `default` and `compact` formats, `status` without `--skip-fetch`,
and every other command.
