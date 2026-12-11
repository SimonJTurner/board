# Agent usage guide

How scripts and AI agents should drive `board`. The rules and the command table for Claude Code and Codex live in the skill, [skills/board/SKILL.md](skills/board/SKILL.md). This page covers the output contract.

## Output contract

- Add `--json` to any `issue` command or to `reindex`, and stdout holds only JSON.
- Exit code 0 means success. On failure the exit code is non-zero, the message goes to stderr, and stdout should not be parsed.

| Command | JSON on stdout |
| -- | -- |
| `issue create`, `assign`, `update`, `note`, `delete` | one `IssueMeta` (for `delete`, the issue that was removed) |
| `issue claim` | one `IssueMeta`, or `null` when nothing is left to claim |
| `issue list` | an array of `IssueMeta` |
| `issue next` | an array of 0 or 1 `IssueMeta` |
| `issue show` | `IssueMeta` fields plus `description`, `created_at`, `file` |
| `reindex` | `{added, updated, removed, skipped}`, each an array of strings |

`IssueMeta` fields: `id`, `number`, `file`, `title`, `status`, `assignee` (omitted when empty), `priority` (omitted when 0), `description_checksum`, `updated_at`.

## Issue references

`<issue>` can be the full ID (`DEMO_1002_api_login`), the short ID (`DEMO_1002`) or the number (`1002`).

## Several agents on one board

Writes are serialised by a per-project lock, so agents never lose each other's changes. To take work, use `issue claim`. It picks the next unassigned `todo` issue, assigns it and sets it `in_progress` in one step, so two agents never get the same issue. Running `issue next` and then `issue assign` is not atomic: another agent can take the issue in between, and your `assign` then fails.

```bash
id=$(board issue claim demo --assignee "$ME" --json | jq -r '.id // empty')
[ -n "$id" ] || exit 0                                  # nothing to do
board issue show demo "$id" --json | jq -r .description
board issue note demo "$id" --text "Started; plan: ..." --author "$ME"
# … work …
board issue update demo "$id" --status done --json
```

Pass long text with `--description-file path` or `--text-file path`. Use `-` as the path to read from stdin.
