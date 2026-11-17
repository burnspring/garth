package main

import "runtime/debug"

// version is Garth's release, numbered as Toft's are (0.10.0 was the first
// under Burnspring, after 0.0.6).
// It lives here, in the source, so every build knows it with no flags.
const version = "0.10.0"

// commit is the git revision the binary was built from, which Go records
// when it builds inside the repository ("" otherwise), with "+dirty" when
// the tree had changes.
var commit = func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var rev, dirty string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) > 7 {
				rev = s.Value[:7]
			} else {
				rev = s.Value
			}
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "+dirty"
			}
		}
	}
	if rev == "" {
		return ""
	}
	return rev + dirty
}()
