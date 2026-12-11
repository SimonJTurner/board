package board

import "runtime/debug"

// Version is set at build time with
// -ldflags "-X github.com/SimonJTurner/board/internal/board.Version=v1.2.3".
// It falls back to the module version for "go install ...@vX" builds.
var Version = "dev"

func init() {
	if Version != "dev" {
		return
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		Version = info.Main.Version
	}
}
