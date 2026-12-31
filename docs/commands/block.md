# block

`gz-git block` runs one command as a block. Inside the block, `status` fetches
each repository once and reuses that result.

```bash
# Interactive: declare the block, work in it, end it with exit
gz-git block -- zsh

# A script or several commands as one block
gz-git block -- ./scripts/morning.sh
gz-git block -- sh -c 'gz-git status ~/work; gz-git status ~/work --format json'
```

## When reuse ends

- The command exits, by itself or by a signal.
- 5 minutes have passed since the block started. The command keeps running;
  `status` fetches again.

Outside a block, `status` always fetches.

## What is reused

| Command                                        | Inside a block                |
| ---------------------------------------------- | ----------------------------- |
| `status`, `forge status`, `workspace status`   | Reuses an earlier fetch       |
| `status --watch`                               | Fetches every time            |
| `forge status --tui`, `workspace status --tui` | Fetches every time            |
| Any of the above with `--skip-fetch`           | Does not fetch, as always     |
| `fetch`, `pull`, `push`, `update`              | Contact the remote every time |

- `--skip-fetch` also wins over `--watch` and `--tui`: with it, they do not
  fetch either.
- Only a successful fetch by one of the three status commands is reused. A
  timeout, an unreachable remote or a refused login is tried again.
- Only the fetch is reused. The branch, the working tree and ahead/behind are
  read again each time.
- Another person's push, or a remote you add, may stay invisible until the block
  ends or 5 minutes have passed. Run `gz-git fetch` to see it earlier.

Text output says in a closing line when a fetch was reused. JSON and YAML use
two fields, which are left out when nothing was reused:

- In a repository's entry, `fetch_reused` is `true` and `fetched_at` is when
  that fetch began.
- At the top level of a `status` summary (`--json --summary`, `--llm`), which
  has no such fields per repository, `fetch_reused` is the number of
  repositories and `fetched_at` is when the oldest of those fetches began.

## Exit code

The exit code is that of the command, 128 + the signal number if a signal ended
it, 127 if the command was not found, and 126 if it could not be started.

The block's records are in `state/blocks/` in the gz-git config directory and
are removed when the block ends. If gz-git itself is killed, a later block
removes them after they have expired.
