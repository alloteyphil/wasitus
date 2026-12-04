package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alloteyphil/wasitus/internal/bundle"
)

// bundleFixtures holds the evidence bundles replayed as regression tests
// (ADR-0017 decision 6), each with a NAME.want.json next to it.
const bundleFixtures = "testdata/bundles"

// saveBundleFixture writes a bundle a test produced into the directory named
// by WASITUS_WRITE_BUNDLES, to refresh the fixtures (see
// testdata/bundles/README.md). It does nothing otherwise.
func saveBundleFixture(t *testing.T, name string, data []byte) {
	t.Helper()
	dir := os.Getenv("WASITUS_WRITE_BUNDLES")
	if dir == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// bundleWant is a fixture's expected replay: the verdict (nil when the run
// did no analysis) and the bundle's own replay_matches (nil likewise).
type bundleWant struct {
	Verdict       *bundle.Verdict `json:"verdict"`
	ReplayMatches *bool           `json:"replay_matches"`
}

// TestBundleFixtures replays every bundle under testdata/bundles: it must
// still decode, and replay must give the verdict its want file names. A
// change to the verdict logic that moves one fails here; update the want
// file only when the new verdict is the right one.
func TestBundleFixtures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(bundleFixtures, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, path := range paths {
		if strings.HasSuffix(path, ".want.json") {
			continue
		}
		n++
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		t.Run(name, func(t *testing.T) {
			b, err := readBundle(path)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(bundleFixtures, name+".want.json"))
			if err != nil {
				t.Fatalf("no want file: %v", err)
			}
			var want bundleWant
			dec := json.NewDecoder(strings.NewReader(string(data)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&want); err != nil {
				t.Fatalf("want file: %v", err)
			}
			if !samePtr(b.ReplayMatches, want.ReplayMatches) {
				t.Errorf("replay_matches %v, want %v", deref(b.ReplayMatches), deref(want.ReplayMatches))
			}
			res, err := replayBundle(b)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case want.Verdict == nil && res.Decision != nil:
				t.Errorf("replay gives %s, want no verdict", describe(summarize(*res.Decision)))
			case want.Verdict != nil && res.Decision == nil:
				t.Errorf("replay gives no verdict, want %s", describe(*want.Verdict))
			case want.Verdict != nil && summarize(*res.Decision) != *want.Verdict:
				t.Errorf("replay gives %s, want %s", describe(summarize(*res.Decision)), describe(*want.Verdict))
			}
		})
	}
	if n < 10 {
		t.Errorf("found %d bundle fixtures, want at least 10", n)
	}
}

func samePtr(a, b *bool) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

func deref(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestReplayCommand(t *testing.T) {
	fixture := filepath.Join(bundleFixtures, "synthetic-S1.json")
	for _, tt := range []struct {
		name     string
		args     []string
		code     int
		out, err string // substrings
	}{
		{"table", []string{fixture}, exitOK, "OUR_SIDE", ""},
		{"markdown", []string{"--format", "markdown", fixture}, exitOK, "OUR_SIDE", ""},
		{"no file", nil, exitUsage, "", "want one bundle file"},
		{"two files", []string{fixture, fixture}, exitUsage, "", "want one bundle file"},
		{"bad format", []string{"--format", "xml", fixture}, exitUsage, "", "--format"},
		{"bad flag", []string{"--nope", fixture}, exitUsage, "", "nope"},
		{"help", []string{"-h"}, exitOK, "", ""},
		{"missing", []string{filepath.Join(t.TempDir(), "none.json")}, exitError, "", "wasitus replay:"},
		// No analysis ran: the timeline, no verdict, exit 0.
		{"no analysis", []string{filepath.Join(bundleFixtures, "no-analysis.json")}, exitOK, "Deployed v2", ""},
		// The bundle records its own mismatch: the note says so and names
		// both verdicts.
		{"recorded mismatch", []string{filepath.Join(bundleFixtures, "mismatch.json")}, exitOK, "",
			"replay_matches: false"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, out, errOut := runCLI(append([]string{"replay"}, tt.args...)...)
			if code != tt.code {
				t.Errorf("exit %d, want %d (stderr %q)", code, tt.code, errOut)
			}
			if !strings.Contains(out, tt.out) {
				t.Errorf("stdout lacks %q:\n%s", tt.out, out)
			}
			if !strings.Contains(errOut, tt.err) {
				t.Errorf("stderr lacks %q: %q", tt.err, errOut)
			}
		})
	}
}

func TestReplayRefusesBadBundles(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"not json":      "nope",
		"no version":    `{"from":"2026-11-26T09:00:00Z"}`,
		"version 2":     `{"bundle_version":2}`,
		"unknown field": `{"bundle_version":1,"surprise":true}`,
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := runCLI("replay", path)
		if code != exitError || !strings.Contains(errOut, "wasitus replay:") {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
	big := filepath.Join(dir, "big.json")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxBundleSize + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if code, _, errOut := runCLI("replay", big); code != exitError || !strings.Contains(errOut, "larger than") {
		t.Errorf("oversized bundle: exit %d, stderr %q", code, errOut)
	}
}

// replayNotes names both verdicts when this build's replay differs from
// the recorded one, and says when there is no verdict to compare.
func TestReplayNotes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(bundleFixtures, "synthetic-S1.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := bundle.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	res, err := replayBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	if notes := replayNotes(b, res); len(notes) != 0 {
		t.Errorf("matching replay: notes %q", notes)
	}
	other := *b.Verdict
	other.Side, other.ChangeID = "EXTERNAL", ""
	b.Verdict = &other
	b.Wasitus.Commit = "abc123"
	notes := replayNotes(b, res)
	if len(notes) != 1 || !strings.Contains(notes[0], "the run gave EXTERNAL") || !strings.Contains(notes[0], "abc123") ||
		!strings.Contains(notes[0], "gives OUR_SIDE") {
		t.Errorf("notes %q, want one naming both verdicts and the build", notes)
	}
	if notes := replayNotes(b, analysisResult{}); len(notes) != 1 || !strings.Contains(notes[0], "replay gives no verdict") {
		t.Errorf("no replayed verdict: notes %q", notes)
	}
	b.Verdict = nil
	if notes := replayNotes(b, analysisResult{}); len(notes) != 0 {
		t.Errorf("no analysis: notes %q", notes)
	}
}
