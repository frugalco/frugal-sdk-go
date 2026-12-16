package frugal

import (
	"runtime/debug"
	"strings"
)

// unknownVersion is reported when the module version cannot be determined.
const unknownVersion = "0+unknown"

// Version is the SDK version reported as the OpenTelemetry instrumentation
// scope version on every emitted metric. It is the module version the
// consumer's build resolved (read with debug.ReadBuildInfo), without the
// leading "v", or "0+unknown" when the build carries no module version.
var Version = moduleVersion()

func moduleVersion() string {
	bi, ok := debug.ReadBuildInfo()
	return versionFromBuildInfo(bi, ok)
}

// versionFromBuildInfo picks the SDK's version out of bi: the main module's
// own version when the SDK is the main module, else the dependency entry
// (preferring a replacement's version when it has one).
func versionFromBuildInfo(bi *debug.BuildInfo, ok bool) string {
	if !ok || bi == nil {
		return unknownVersion
	}
	version := ""
	if bi.Main.Path == modulePath {
		version = bi.Main.Version
	} else {
		for _, dep := range bi.Deps {
			if dep == nil || dep.Path != modulePath {
				continue
			}
			version = dep.Version
			if r := dep.Replace; r != nil && r.Version != "" && r.Version != "(devel)" {
				version = r.Version
			}
			break
		}
	}
	version = strings.TrimPrefix(version, "v")
	if version == "" || version == "(devel)" {
		return unknownVersion
	}
	return version
}

// instrumentationName is the OpenTelemetry instrumentation scope name every
// Frugal metric is reported under.
const instrumentationName = "frugal-metrics"
