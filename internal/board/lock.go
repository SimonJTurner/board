package board

import (
	"os"
	"path/filepath"
)

const lockFileName = ".lock"

// withProjectLock runs fn while holding an exclusive, cross-process lock on the
// project directory, so concurrent CLI invocations (e.g. several agents) never
// interleave a read-modify-write of board.json.
func withProjectLock(projectPath string, fn func() error) error {
	f, err := os.OpenFile(filepath.Join(projectPath, lockFileName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockFile(f); err != nil {
		return err
	}
	defer func() { _ = unlockFile(f) }()
	return fn()
}
