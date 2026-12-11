#!/usr/bin/env sh
# Link this repo's agent skill into Claude Code (~/.claude/skills) and Codex (~/.agents/skills).
# Re-runnable; leaves alone anything at the destination that is not already this link.
set -eu
SRC=$(cd "$(dirname "$0")/../skills/board" && pwd)
for dir in "$HOME/.claude/skills" "$HOME/.agents/skills"; do
  mkdir -p "$dir"
  dest="$dir/board"
  if [ -L "$dest" ] && [ "$(readlink "$dest")" = "$SRC" ]; then continue; fi
  if [ -e "$dest" ] || [ -L "$dest" ]; then echo "skip $dest: something else is there" >&2; continue; fi
  ln -s "$SRC" "$dest" && echo "linked $dest"
done
