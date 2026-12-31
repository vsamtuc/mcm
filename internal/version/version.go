// Package version identifies the MCM build shared by the API, UI and CLI.
package version

import "runtime/debug"

// Make and Docker supply the Git description at link time.
var buildVersion string

type Info struct {
	Version string `json:"version"`
}

func Current() Info {
	if buildVersion != "" {
		return Info{Version: buildVersion}
	}
	// Direct go build and go install can provide a module version.
	if b, ok := debug.ReadBuildInfo(); ok && b.Main.Version != "" && b.Main.Version != "(devel)" {
		return Info{Version: b.Main.Version}
	}
	return Info{Version: "devel"}
}
