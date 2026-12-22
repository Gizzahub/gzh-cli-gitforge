# Agent interface scope

The `agent_interface` declaration in `engineering.json` covers one query:

```bash
gz-git status [directory] --skip-fetch --format json
gz-git status [directory] --skip-fetch --format llm
```

It reports the state of the repositories the scan finds. Find the command and its
options with `gz-git --help` and `gz-git status --help`.

## What the scan covers

The scan checks the directory itself and its direct children. `--scan-depth N`
goes deeper. The gz-git configuration can change the default depth, which the flag
overrides, and can add exclude patterns, which `--exclude` does not replace. A
configured exclusion is reported on stderr.

The scan does not enter hidden directories or directories named `node_modules`,
`vendor`, `target`, `build`, `dist` or `__pycache__`. It also skips a subdirectory
it cannot read, without an error. The result does not list what was skipped, so an
absent repository is not proof that it does not exist.

## Effects

With `--skip-fetch` the command contacts no remote and changes no commit, ref or
working-tree file. Git may refresh its own index cache while reading the status.
In a partial clone, a status that needs a missing object reports that repository
as `error` instead of downloading the object. This needs Git 2.45 or later; an
older Git ignores the setting and may contact the remote.

Without `--skip-fetch` it runs `git fetch --all --prune`, which updates and
removes remote-tracking refs; that form is outside this scope.

## Reading the result

The result goes to stdout. Diagnostics, including the `--verbose` log, go to
stderr. `--quiet` does not suppress either format.

| Exit code | Meaning                                                 | stdout |
| --------- | ------------------------------------------------------- | ------ |
| 0         | The query ran and no repository is in the `error` state | result |
| 1         | Invalid option, unreadable directory, or a failed scan  | empty  |
| 2         | The query ran and at least one repository is in `error` | result |

Exit code 0 does not mean every repository is healthy. `warning` and
`unreachable` also return 0, so read the counts:

- `summary` holds `healthy`, `warning`, `error`, `unreachable` and `total`. The
  four states add up to `total`, which equals `total_repositories`.
- `unreachable` under `--skip-fetch` means the repository could not be opened or
  its basic information could not be read. Its `error` field holds the cause.
- `error` means a conflict, uncommitted changes on a branch that is behind its
  upstream, or a working tree whose status could not be read.
- `repositories` lists every repository the scan found. Nothing is truncated, and the order is
  not stable between runs; match entries by `path`.
- `network_status` is `ok` under `--skip-fetch` because no remote was checked, and
  absent for a repository that could not be opened. It is not evidence that a
  remote is reachable. Ahead and behind counts come from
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
