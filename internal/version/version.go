// Package version says which release this binary is.
package version

import (
	"runtime/debug"
	"strings"
)

// set by release builds with -ldflags "-X ...version.release=1.2.3"
var release string

// String returns a version such as "1.2.3", or "dev" when it is not known.
func String() string {
	if release != "" {
		return release
	}
	// Set by "go install ...@v1.2.3".
	if info, ok := debug.ReadBuildInfo(); ok && strings.HasPrefix(info.Main.Version, "v") {
		return info.Main.Version[1:]
	}
	return "dev"
}
