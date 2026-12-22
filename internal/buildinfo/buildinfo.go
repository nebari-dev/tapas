// Package buildinfo says which build of javo is running: the release tag
// and the commit it was built from.
package buildinfo

import (
	"os"
	"runtime/debug"
)

// Set at link time (scripts/build/cross-build-javo.sh, the Dockerfile):
//
//	-X github.com/nebari-dev/javo/internal/buildinfo.version=v0.2.22
//	-X github.com/nebari-dev/javo/internal/buildinfo.commit=<full sha>
var version, commit string

// imageVersion names the variable a release image sets to its tag: the
// release compiles javo from the commit before the tag exists
// (.github/workflows/release-binaries.yml), so the version is not linked in.
const imageVersion = "JAVO_VERSION"

// Info is the running build. Version is the release tag, or "dev" for a
// build that is not a release; Commit is the full commit sha, empty when
// the build does not know it.
type Info struct {
	Version string
	Commit  string
}

// Get returns the running build.
func Get() Info {
	return resolve(version, os.Getenv(imageVersion), commit, debug.ReadBuildInfo)
}

// resolve fills what the linker did not set: the version is the one the
// image names, else "dev", and the commit is the one Go stamps into a
// build made inside a git checkout.
func resolve(v, image, c string, read func() (*debug.BuildInfo, bool)) Info {
	if v == "" {
		v = image
	}
	if v == "" {
		v = "dev"
	}
	if c == "" {
		if bi, ok := read(); ok {
			for _, s := range bi.Settings {
				if s.Key == "vcs.revision" {
					c = s.Value
				}
			}
		}
	}
	return Info{Version: v, Commit: c}
}
