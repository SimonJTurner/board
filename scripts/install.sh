#!/usr/bin/env sh
# One-line install: curl -fsSL https://raw.githubusercontent.com/SimonJTurner/board/main/scripts/install.sh | sh
# Downloads the latest board binary for your OS/arch and installs to a dir in PATH.

set -e

REPO="${BOARD_INSTALL_REPO:-SimonJTurner/board}"
BASE_URL="https://github.com/${REPO}/releases/latest/download"

# Detect OS (GOOS)
case "$(uname -s)" in
  Darwin)  GOOS=darwin ;;
  Linux)   GOOS=linux ;;
  MINGW*|MSYS*|CYGWIN*) GOOS=windows ;;
  *)
    echo "Unsupported OS: $(uname -s). Download a release from https://github.com/${REPO}/releases" >&2
    exit 1
    ;;
esac

# Detect arch (GOARCH)
case "$(uname -m)" in
  x86_64|amd64) GOARCH=amd64 ;;
  aarch64|arm64) GOARCH=arm64 ;;
  *)
    echo "Unsupported arch: $(uname -m). Download a release from https://github.com/${REPO}/releases" >&2
    exit 1
    ;;
esac

FILENAME="board-${GOOS}-${GOARCH}"
[ "$GOOS" = "windows" ] && FILENAME="${FILENAME}.exe"

# Install dir: prefer BOARD_BIN, then /usr/local/bin, then ~/.local/bin, then ~/bin
if [ -n "${BOARD_BIN:-}" ]; then
  BIN_DIR="$BOARD_BIN"
else
  if [ -w /usr/local/bin ] 2>/dev/null; then
    BIN_DIR=/usr/local/bin
  elif [ -w "$HOME/.local/bin" ] 2>/dev/null || mkdir -p "$HOME/.local/bin" 2>/dev/null; then
    BIN_DIR="$HOME/.local/bin"
  else
    BIN_DIR="$HOME/bin"
    mkdir -p "$BIN_DIR" 2>/dev/null || true
  fi
fi

if [ -n "${BOARD_INSTALL_DRY_RUN:-}" ]; then
  echo "DRY RUN: would download ${BASE_URL}/${FILENAME}"
  echo "DRY RUN: would install to ${BIN_DIR}/board$([ "$GOOS" = "windows" ] && echo .exe)"
  exit 0
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "Downloading board ${GOOS}/${GOARCH} to ${BIN_DIR}..."
if ! curl -fsSL "${BASE_URL}/${FILENAME}" -o "${TMP}/board"; then
  echo "Download failed. Check https://github.com/${REPO}/releases for available builds." >&2
  exit 1
fi

# Verify the SHA-256 against the release's checksums.txt.
if curl -fsSL "${BASE_URL}/checksums.txt" -o "${TMP}/checksums.txt" 2>/dev/null; then
  WANT=$(awk -v f="$FILENAME" '$2 == f || $2 == "*"f {print $1}' "${TMP}/checksums.txt")
  if command -v sha256sum >/dev/null 2>&1; then
    GOT=$(sha256sum "${TMP}/board" | awk '{print $1}')
  else
    GOT=$(shasum -a 256 "${TMP}/board" | awk '{print $1}')
  fi
  if [ -z "$WANT" ] || [ "$WANT" != "$GOT" ]; then
    echo "Checksum verification failed for ${FILENAME} (want ${WANT:-none}, got ${GOT})." >&2
    exit 1
  fi
  echo "Checksum verified."
else
  echo "Warning: release has no checksums.txt; skipping verification." >&2
fi

chmod +x "${TMP}/board"

# Verify downloaded binary matches this machine (catches wrong-arch installs e.g. from CI/shared paths)
if command -v file >/dev/null 2>&1; then
  FILE_TYPE=$(file "${TMP}/board" 2>/dev/null || true)
  case "$GOOS" in
    darwin)
      if ! echo "$FILE_TYPE" | grep -q "Mach-O"; then
        echo "Downloaded binary is not a macOS executable (got: $FILE_TYPE). Run this script on your Mac, not in a container or CI." >&2
        exit 1
      fi
      ;;
    linux)
      if ! echo "$FILE_TYPE" | grep -q "ELF"; then
        echo "Downloaded binary is not a Linux executable (got: $FILE_TYPE). Run this script on the target machine." >&2
        exit 1
      fi
      ;;
    windows)
      if ! echo "$FILE_TYPE" | grep -q "PE32"; then
        echo "Downloaded binary is not a Windows executable (got: $FILE_TYPE). Run this script on the target machine." >&2
        exit 1
      fi
      ;;
  esac
fi

if [ "$GOOS" = "windows" ]; then
  mv "${TMP}/board" "${BIN_DIR}/board.exe"
  echo "Installed to ${BIN_DIR}/board.exe"
else
  mv "${TMP}/board" "${BIN_DIR}/board"
  echo "Installed to ${BIN_DIR}/board"
fi

if ! command -v board >/dev/null 2>&1; then
  echo "Ensure ${BIN_DIR} is in your PATH."
fi
