package frugal_test

import (
	"runtime/debug"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

func TestModuleVersion(t *testing.T) {
	const path = "github.com/frugalco/frugal-sdk-go"
	dep := func(version string, replace *debug.Module) *debug.Module {
		return &debug.Module{Path: path, Version: version, Replace: replace}
	}
	other := &debug.Module{Path: "example.com/other", Version: "v9.9.9"}

	cases := []struct {
		name string
		bi   *debug.BuildInfo
		ok   bool
		want string
	}{
		{"main module", &debug.BuildInfo{Main: debug.Module{Path: path, Version: "v1.2.3"}}, true, "1.2.3"},
		{"dependency", &debug.BuildInfo{Main: debug.Module{Path: "example.com/app"}, Deps: []*debug.Module{other, dep("v0.9.0", nil)}}, true, "0.9.0"},
		{"replace with version", &debug.BuildInfo{Deps: []*debug.Module{dep("v0.9.0", &debug.Module{Path: "example.com/fork", Version: "v0.9.1"})}}, true, "0.9.1"},
		{"replace without version", &debug.BuildInfo{Deps: []*debug.Module{dep("v0.9.0", &debug.Module{Path: "/local/dir"})}}, true, "0.9.0"},
		{"directory replace", &debug.BuildInfo{Deps: []*debug.Module{dep("v0.9.0", &debug.Module{Path: "/local/dir", Version: "(devel)"})}}, true, "0.9.0"},
		{"devel main", &debug.BuildInfo{Main: debug.Module{Path: path, Version: "(devel)"}}, true, "0+unknown"},
		{"devel dependency", &debug.BuildInfo{Deps: []*debug.Module{dep("(devel)", nil)}}, true, "0+unknown"},
		{"empty version", &debug.BuildInfo{Main: debug.Module{Path: path}}, true, "0+unknown"},
		{"no match", &debug.BuildInfo{Main: debug.Module{Path: "example.com/app", Version: "v3.0.0"}, Deps: []*debug.Module{other}}, true, "0+unknown"},
		{"nil build info", nil, true, "0+unknown"},
		{"build info not ok", &debug.BuildInfo{Main: debug.Module{Path: path, Version: "v1.0.0"}}, false, "0+unknown"},
		{"pre-release strips leading v", &debug.BuildInfo{Deps: []*debug.Module{dep("v1.0.0-rc.1", nil)}}, true, "1.0.0-rc.1"},
		{"version without v", &debug.BuildInfo{Main: debug.Module{Path: path, Version: "0.4.0"}}, true, "0.4.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := frugal.VersionFromBuildInfo(tc.bi, tc.ok); got != tc.want {
				t.Fatalf("version = %q, want %q", got, tc.want)
			}
		})
	}
}
