# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Releases are published at [GitHub Releases](https://github.com/SimonJTurner/board/releases).

## [Unreleased]

### Fixed

- `board update` reads the release tag from the redirect chain (GitHub's final CDN URL has no tag), so it reports the version, skips the download when already up to date, and verifies against that tag's `checksums.txt`.

## [0.7.0] - 2026-12-11

### Security

- Project names are validated: `board project delete ..` (or `.`, `_archive`, `a/b`) no longer deletes directories outside the project. Destructive commands also require the target to hold a `board.json`.
- `board update` no longer takes the release repo from the current directory's git remote, and it verifies the download against the release's `checksums.txt` (`--no-verify` to skip). The install script verifies checksums too.

### Fixed

- Concurrent writers no longer lose issues: every write takes a per-project lock, and temp files are unique and fsynced.
- A newline in a title or assignee can no longer inject front-matter fields. Duplicate front-matter keys are rejected when parsing.
- Editing an issue from the watch TUI now reindexes, so `board.json` and hooks see the edit.
- `board update` stages the download next to the executable, so the rename no longer fails across filesystems, and it handles a running `.exe` on Windows.
- `watch` hooks run on a background worker with `--hook-timeout`, so they no longer freeze the TUI.

### Added

- `board issue claim`: atomically takes the next unassigned todo.
- `board issue note`, `board issue delete`, `board reindex`, `board version`.
- Issue priority (`--priority`), used by `next` and `claim`. `issue list` gains `--assignee` and `--sort priority`.
- Issues can be referred to by number (`1002`) or short ID (`DEMO_1002`).
- `--description-file` / `--text-file` (`-` for stdin).
- Flags and positional arguments can come in any order.
- `issue_priority_changed` and `issue_deleted` watch events.
- CI workflow (vet, staticcheck, race tests, cross-compile) on pushes and PRs. Release binaries embed their version and ship `checksums.txt`.
- CHANGELOG.md (this file).

## Earlier releases

See the [releases page](https://github.com/SimonJTurner/board/releases) for v0.6.2 and earlier.

[Unreleased]: https://github.com/SimonJTurner/board/compare/v0.7.0...HEAD
[0.7.0]: https://github.com/SimonJTurner/board/releases/tag/v0.7.0
