package main

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	module := func(version, sum string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version, Sum: sum}}
	}
	tests := []struct {
		name string
		set  string
		info *debug.BuildInfo
		want string
	}{
		{"release build", "0.3.0", module("v0.3.0+dirty", ""), "0.3.0"},
		{"release tooling wins over the module", "0.3.0", module("v0.2.0", "h1:x"), "0.3.0"},
		{"go install of a tag", devVersion, module("v0.3.0", "h1:x"), "0.3.0"},
		{"go install of a commit", devVersion, module("v0.3.1-0.20261222235104-c99373009e79", "h1:x"), "0.3.1-0.20261222235104-c99373009e79"},
		{"checkout on a tag", devVersion, module("v0.3.0", ""), devVersion},
		{"checkout without a version", devVersion, module("(devel)", ""), devVersion},
		{"no build info", devVersion, nil, devVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveVersion(tt.set, tt.info); got != tt.want {
				t.Errorf("resolveVersion = %q, want %q", got, tt.want)
			}
		})
	}
}
