---
name: board
description: Track work as issues on a local `board` project (Trello-style markdown issues under ~/.board, statuses todo/in_progress/done/cancelled). Use when the user mentions "board", "the board", "my board", "board issue", asks to create, list, pull, claim, assign, update, note or close local issues, or when a workflow says its tracker is board.
---

# board

`board` is a local issue tracker. Each project is a folder under `~/.board/<project>/` (or `$BOARD_STORAGE_DIR`), with one markdown file per issue and a `board.json` index. Always go through the CLI. If a file was edited by hand anyway, run `board reindex <project>` so `board.json` and `board watch` pick up the change.

## Rules that avoid surprises

- **Always name the project.** When the project is left out, `board` takes it from the current git repository's folder name. In a worktree that is the worktree's folder, not the project, so pass the project as the first argument after the subcommand.
- **Use `--json`** whenever you read the output. On success, stdout is JSON only. On failure the exit code is non-zero and the message is on stderr.
- **Refer to an issue** by its full ID (`DEMO_1002_api_login`), its short ID (`DEMO_1002`) or its number (`1002`). IDs survive a title change, and numbers are never reused.
- **Take work with `issue claim`**, not `next` followed by `assign`. Claim is atomic: when several agents share a board, each issue goes to exactly one of them.
- **A description update replaces the whole description.** To add progress or findings, use `issue note`, which appends. Pass long text with `--description-file file.md` or `--text-file file.md` (use `-` for stdin).
- **Title and assignee must be a single line.**
- **Order:** `next` and `claim` take the highest `--priority` first (default 0), then the lowest number.

## Commands

| Do | Command |
| -- | -- |
| Create a project | `board init <project>` |
| List projects | `board project list [--archived]` |
| Archive or delete a project | `board project archive <name>`, `board project delete <name>` (only when the user asks) |
| Create an issue | `board issue create <project> --title "…" [--description "…" \| --description-file f] [--assignee …] [--priority N] --json` |
| Claim the next todo | `board issue claim <project> --assignee <who> --json` (`null` when there is nothing to claim) |
| Peek at the next todo | `board issue next <project> --json` (an array of 0 or 1; claims nothing) |
| List issues | `board issue list <project> [--status todo\|in_progress\|done\|cancelled] [--assignee …] [--sort priority] [--limit N] --json` |
| Read one in full | `board issue show <project> <issue> --json` (adds `description`, `file`, timestamps) |
| Take a specific one | `board issue assign <project> <issue> --assignee <who> --json` (fails if someone else holds it) |
| Add a progress note | `board issue note <project> <issue> --text "…" --author <who> --json` |
| Change it | `board issue update <project> <issue> [--status …] [--title …] [--description …] [--assignee …] [--priority N] --json` |
| Delete an issue | `board issue delete <project> <issue> --json` (only when the user asks) |
| Resync after hand edits | `board reindex <project> --json` |
| Watch live | `board watch <project>` (a TUI for people), or `--plain --hook-cmd "<cmd>"` to get each event as JSON on stdin |

Any status can move to any other.

## A typical pull loop

```bash
id=$(board issue claim demo --assignee "$ME" --json | jq -r '.id // empty')
[ -n "$id" ] || exit 0                                    # nothing to do
board issue show demo "$id" --json | jq -r .description   # read the task
# … work …
board issue note demo "$id" --text "Done: …" --author "$ME" --json
board issue update demo "$id" --status done --json
```
