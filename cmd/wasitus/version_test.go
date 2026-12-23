package main

import (
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/alloteyphil/wasitus/internal/bundle"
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
		{"checkout on a tag, or vendored", devVersion, module("v0.3.0", ""), devVersion},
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

// Everything that shows or records the version uses the installed one.
func TestInstalledVersionIsUsed(t *testing.T) {
	old := readBuildInfo
	t.Cleanup(func() { readBuildInfo = old })
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3", Sum: "h1:x"}}, true
	}

	t.Run("version command", func(t *testing.T) {
		if code, out, _ := runCLI("version"); code != exitOK || out != "wasitus 1.2.3\n" {
			t.Errorf("version = %d, %q", code, out)
		}
	})
	t.Run("bundle", func(t *testing.T) {
		if got := newBundle(bundleRun{}).Wasitus.Version; got != "1.2.3" {
			t.Errorf("bundle records version %q, want 1.2.3", got)
		}
	})
	t.Run("replay note", func(t *testing.T) {
		b, err := readBundle(filepath.Join(bundleFixtures, "synthetic-S1.json"))
		if err != nil {
			t.Fatal(err)
		}
		res, err := replayBundle(b)
		if err != nil {
			t.Fatal(err)
		}
		b.Verdict = &bundle.Verdict{Side: "EXTERNAL"}
		notes := replayNotes(b, res)
		if len(notes) != 1 || !strings.Contains(notes[0], "replaying with wasitus 1.2.3 gives") {
			t.Errorf("notes = %q", notes)
		}
	})
}
