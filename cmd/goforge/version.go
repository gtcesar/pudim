package main

import (
	"runtime/debug"
	"strings"
)

// version is the release this build belongs to. GoForge has had no
// release yet, so it is the next one with -dev: 0.x says the IDE is still
// changing shape, and -dev says this is not a tagged build. A release
// build sets it with -ldflags "-X main.version=0.1.0".
var version = "0.1.0-dev"

// buildVersion is version plus the commit the binary was built from, as
// the go command recorded it: "0.1.0-dev+8bf63c4", with ".dirty" when the
// tree had uncommitted changes. Nothing here is typed by hand, so a build
// cannot claim a commit it was not made from. A release build (no -dev)
// is reported as it is.
//
// Known limitation: a binary built outside the Git checkout, or with
// -buildvcs=false, carries no commit and reports the bare version.
func buildVersion() string {
	if !strings.HasSuffix(version, "-dev") {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return version
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	v := version + "+" + rev
	if dirty {
		v += ".dirty"
	}
	return v
}
