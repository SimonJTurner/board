# agent-board

[![CI](https://github.com/SimonJTurner/board/actions/workflows/ci.yml/badge.svg)](https://github.com/SimonJTurner/board/actions/workflows/ci.yml)
[![Go 1.24+](https://img.shields.io/badge/Go-1.24+-00ADD8?logo=go)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/SimonJTurner/board?include_prereleases)](https://github.com/SimonJTurner/board/releases)

Small local Go CLI for Trello-style issue tracking for agent workflows.

**Agents / automation:** see [AGENT.md](AGENT.md) for `--json` output shapes and example flows. For Claude Code or Codex, `make install-skill` links the [board skill](skills/board/SKILL.md) into `~/.claude/skills` and `~/.agents/skills`.

## Quick start

One-line install (no Go or repo clone required; the binary is checked against the release's `checksums.txt`):

```bash
curl -fsSL https://raw.githubusercontent.com/SimonJTurner/board/main/scripts/install.sh | sh
```

Then:

```bash
board init
board issue create --title "First task" --description "..."
board issue claim --assignee me
```

Other options: `go install github.com/SimonJTurner/board/cmd/board@latest` (requires Go 1.24+), or [download a release](https://github.com/SimonJTurner/board/releases) and put the binary in your `PATH`.

## Storage

Each project lives at `~/.board/<project>/`. Set **`BOARD_STORAGE_DIR`** to an absolute path to use a different root.

```
~/.board/
├── _archive/              # archived projects (board project archive)
│   └── <archived-project>/
└── <project>/
    ├── board.json         # metadata index
    ├── .lock              # serialises concurrent writers
    └── <SLUG>_<NUMBER>_<TITLE_SLUG>.md   # one file per issue, e.g. FOO_1001_create_some_feature.md
```

Project names may not contain `/` or `\`, start with `.` or `_`, or contain control characters.

Every write takes an exclusive lock on the project, so several agents can safely create, claim and update issues at the same time.

## Issues

Each issue markdown file stores the title, status, assignee, priority, timestamps and description (the body).

- **Statuses:** `todo`, `in_progress`, `done`, `cancelled`. Any status can move to any other.
- **Priority:** an integer, default 0. `issue next` and `issue claim` take the highest priority first, then the lowest number.
- **Referring to an issue:** use the full ID (`DEMO_1002_api_login`), the short ID (`DEMO_1002`) or the number (`1002`). IDs don't change when the title does, and numbers are never reused.
- **Title and assignee** must be a single line.

## Commands

| Command | Notes |
| -- | -- |
| `board init [project]` | |
| `board project list [--archived]` | |
| `board project archive <name>` | moves to `_archive/` |
| `board project delete <name>` | |
| `board issue create [project] --title … [--description … \| --description-file path\|-] [--assignee …] [--priority N] [--json]` | |
| `board issue claim [project] --assignee … [--json]` | atomically takes the next unassigned `todo` and sets it `in_progress`; `null` when there is none |
| `board issue assign [project] <issue> --assignee … [--status …] [--json]` | fails if someone else holds it |
| `board issue update [project] <issue> [--status …] [--title …] [--description … \| --description-file …] [--assignee …] [--priority N] [--json]` | the description is replaced whole |
| `board issue note [project] <issue> (--text … \| --text-file path\|-) [--author …] [--json]` | appends a timestamped note to the description |
| `board issue delete [project] <issue> [--json]` | |
| `board issue list [project] [--status …] [--assignee …] [--sort number\|priority] [--limit N] [--json]` | |
| `board issue next [project] [--json]` | an array of 0 or 1; read-only (use `claim` to take it) |
| `board issue show [project] <issue> [--json]` | full issue including the description |
| `board reindex [project] [--json]` | rebuilds `board.json` from the issue files after hand edits |
| `board watch [project] [--interval 2s] [--hook-cmd "cmd"] [--hook-timeout 30s] [--plain]` | |
| `board update [--release-repo owner/repo] [--no-verify] [--force] [--repo /path]` | |
| `board version` | |
| `board completion <bash\|zsh>` | |

When the project is left out, it is taken from the current git repository's folder name. Flags and positional arguments can come in any order.

## Watch

By default `watch` opens an interactive TUI:

- `j` / `k` move the selection
- `Enter` opens issue details. In the details view, `Enter` opens the issue file in `$EDITOR` (default `vim`). When the editor closes, the board is reindexed so the edit reaches `board.json` and the watchers.
- `b` goes back, `q` quits

The footer always shows how many issues are still `todo`. Use `--plain` for one line per event instead.

`--hook-cmd` runs once per event with the event JSON on stdin. Hooks run in order on a background worker, so a slow hook never stalls the watch. A hook is killed after `--hook-timeout`. Hook failures are logged and do not stop the watch.

Event types (`internal/board/types.go`): `issue_created`, `issue_status_changed`, `issue_assignee_changed`, `issue_title_changed`, `issue_description_changed`, `issue_priority_changed`, `issue_deleted`.

`watch` compares `board.json` snapshots. If you edit issue files outside the TUI, run `board reindex` so the change is picked up.

## Shell completion

Add one of these to your shell's rc file:

```bash
source <(board completion bash)   # ~/.bashrc
source <(board completion zsh)    # ~/.zshrc
```

From this repo you can also `source scripts/board-completion.sh`, which picks the right shell for you.

## Updating

`board update` downloads the latest release from `SimonJTurner/board` for the running binary's OS and architecture. It checks the download's SHA-256 against the release's `checksums.txt` before replacing the binary, and does nothing if you're already on the latest version. To use a fork, pass `--release-repo owner/repo` or set `BOARD_RELEASE_REPO`. The current directory's git remote is never used. Contributors can run `board update --repo /path/to/board` to build from a local clone.

**If you get `zsh: exec format error: board`**, the binary on your `PATH` was built for a different OS or architecture. Reinstall with the one-line installer above.

## Development

```bash
make build    # ./board, with the version from git describe
make test     # go test -race ./...
make lint     # go vet + staticcheck
make install  # go install with version ldflags
```

CI (`.github/workflows/ci.yml`) runs vet, staticcheck, race tests and cross-compiles on every push and PR.

## Releases

`make release` (or `release-minor` / `release-major`) bumps the latest `vX.Y.Z` tag and pushes it. You can override parts with `MAJOR=1 PATCH=0 make release`. Pushing the tag triggers `.github/workflows/release.yml`, which runs the tests, cross-compiles `board-<GOOS>-<GOARCH>` binaries (`.exe` on Windows) with the version embedded, writes `checksums.txt`, and publishes everything as a GitHub Release.

## License

MIT. See [LICENSE](LICENSE).
