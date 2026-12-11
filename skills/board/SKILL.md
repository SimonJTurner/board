---
name: board
description: Track work as issues on a local `board` project (Trello-style markdown issues under ~/.board, statuses todo/in_progress/done/cancelled). Use when the user mentions "board", "the board", "my board", "board issue", asks to create, list, pull, assign, update or close local issues, or when a workflow says its tracker is board.
---

# board

`board` is a local issue tracker. Each project is a folder under `~/.board/<project>/` (or `$BOARD_STORAGE_DIR`), with one markdown file per issue and a `board.json` index. Always go through the CLI. Never edit the files by hand, because `board.json` and `board watch` would miss the change.

## Rules that avoid surprises

- **Always name the project.** When the project is left out, `board` takes it from the current git repository's folder name. In a worktree that is the worktree's folder, not the project, so pass the project as the first argument after the subcommand.
- **Use `--json`** whenever you read the output. On success, stdout is JSON only. On failure the exit code is non-zero and the message is on stderr.
- **IDs are full strings** like `DEMO_1002_api_login`, taken from `id` in the JSON. A bare number such as `1002` is not found. An ID survives a title change.
- **A description update replaces the whole description.** To change part of it, read it with `issue show`, edit the text, and write it all back. Pass multi-line text with `--description "$(cat file.md)"`.
- **`issue next` takes the lowest-numbered `todo` issue.** It knows nothing of priority, so create issues in the order you want them pulled.

## Commands

| Do | Command |
| -- | -- |
| Create a project | `board init <project>` |
| List projects | `board project list [--archived]` |
| Archive or delete a project | `board project archive <name>`, `board project delete <name>` (only when the user asks) |
| Create an issue | `board issue create <project> --title "…" --description "…" [--assignee …] --json` |
| List issues | `board issue list <project> [--status todo\|in_progress\|done\|cancelled] [--limit N] --json` |
| Pull the next todo | `board issue next <project> --json` (an array of 0 or 1) |
| Read one in full | `board issue show <project> <id> --json` (adds `description`, `file`, timestamps) |
| Take one | `board issue assign <project> <id> --assignee <who> --status in_progress --json` |
| Change it | `board issue update <project> <id> [--status …] [--title …] [--description …] [--assignee …] --json` |
| Watch live | `board watch <project>` (a TUI for people), or `--plain --hook-cmd "<cmd>"` to get each event as JSON on stdin |

Any status can move to any other.

## A typical pull loop

```bash
id=$(board issue next demo --json | jq -r '.[0].id // empty')
[ -n "$id" ] || exit 0                                    # nothing to do
board issue show demo "$id" --json | jq -r .description   # read the task
board issue assign demo "$id" --assignee "$ME" --status in_progress --json
# … work …
board issue update demo "$id" --status done --json
```
