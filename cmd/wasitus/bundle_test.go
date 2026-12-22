package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/redact"
)

// changesOnly writes a config with only a changes file: no error or traffic
// source, so no analysis runs.
func changesOnly(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "changes.yaml"), "- {time: \"2026-11-26T09:05:00Z\", service: orders-service, title: Deployed v2 by jane@example.com}\n")
	cfg := filepath.Join(dir, "wasitus.yaml")
	write(t, cfg, "timezone: UTC\nlookback: 60m\nsources:\n  changes_file: changes.yaml\ninternal_hosts: [billing-db]\n")
	return cfg
}

func TestBundleWithoutAnalysis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.json")
	code, _, errOut := runCLI("timeline", "--config", changesOnly(t), "--from", "2026-11-26T09:00:00Z",
		"--to", "2026-11-26T09:30:00Z", "--bundle", path)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bundle.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	saveBundleFixture(t, "no-analysis", data)
	if b.State.AnalysisRan || b.Verdict != nil || b.ReplayMatches != nil {
		t.Errorf("no analysis ran, but state %+v, verdict %v, replay_matches %v", b.State, b.Verdict, b.ReplayMatches)
	}
	if b.State.ErrorsSource != bundle.SourceNone || b.State.TrafficSource != bundle.SourceNone {
		t.Errorf("source states %q/%q, want none", b.State.ErrorsSource, b.State.TrafficSource)
	}
	if len(b.Events) != 1 || strings.Contains(b.Events[0].Title, "jane@") {
		t.Errorf("events %+v: want the one change, redacted", b.Events)
	}
	if len(b.InternalHosts) != 1 || b.InternalHosts[0] != "billing-db" {
		t.Errorf("internal hosts %q, want the config's", b.InternalHosts)
	}
	if res, err := replayBundle(b); err != nil || res.Verdict != nil {
		t.Errorf("replay of a run with no analysis: %+v, %v", res, err)
	}
}

func TestBundleWriteFailureExitsWithError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-dir", "b.json")
	code, out, errOut := runCLI("timeline", "--config", changesOnly(t), "--from", "2026-11-26T09:00:00Z",
		"--to", "2026-11-26T09:30:00Z", "--bundle", path)
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(errOut, "write bundle") {
		t.Errorf("stderr %q does not say the bundle was not written", errOut)
	}
	if !strings.Contains(out, "Deployed v2") {
		t.Errorf("the timeline was not printed before the failure:\n%s", out)
	}
}

// A user rule matching an attribute value that redaction rewrites (a
// 19-digit number that passes the Luhn check becomes [card]) classifies the
// live samples but not the replayed ones: the bundle says so.
func TestBundleRecordsReplayMismatch(t *testing.T) {
	const ref = "4146700350817127748"
	if redact.New().String(ref) == ref {
		t.Fatalf("redaction keeps %s; pick another value", ref)
	}
	rules := []byte("- {id: suspended, class: account, match: {all: [{attr_equals: {provider.ref: \"" + ref + "\"}}]}}\n")
	from := blameT0
	var samples []collector.ErrorSample
	for i := range 20 {
		samples = append(samples, collector.ErrorSample{Time: from.Add(time.Duration(i) * time.Minute), Service: "orders-service",
			Message: "request failed", Attrs: map[string]string{"provider.ref": ref}}) // only the user rule can classify it
	}
	b := &bundle.Bundle{
		Version: bundle.Version, From: from, To: from.Add(30 * time.Minute), Lookback: "0s", Now: from.Add(31 * time.Minute),
		State:         bundle.State{AnalysisRan: true, ErrorsSource: bundle.SourceOK, ErrorsSourceName: "signoz", TrafficSource: bundle.SourceNone},
		InternalHosts: []string{"orders-service"},
		Rules:         string(rules),
		ErrorQueries:  []bundle.ErrorQuery{{From: from, To: from.Add(30 * time.Minute), Samples: samples}},
	}
	live, err := replayBundle(b) // unredacted: what the live run saw
	if err != nil || live.Decision == nil {
		t.Fatalf("live analysis: %+v, %v", live, err)
	}
	v := summarize(*live.Decision)
	b.Verdict = &v

	path := filepath.Join(t.TempDir(), "b.json")
	warning, err := writeBundle(path, b, rules)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warning, "replay_matches: false") {
		t.Errorf("warning %q, want one about the mismatch", warning)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := bundle.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	saveBundleFixture(t, "mismatch", data)
	if got.ReplayMatches == nil || *got.ReplayMatches || got.Replayed == nil || *got.Replayed == v {
		t.Errorf("replay_matches %v, replayed %+v, live %+v: want a recorded mismatch", got.ReplayMatches, got.Replayed, v)
	}
	if !got.Header.RulesFile {
		t.Error("header does not say the rules file is included")
	}
}

// Redaction rewrites the samples' messages and a change title, and the
// verdict survives it: the common case, which the scenario bundles (no
// personal data in their inputs) do not exercise.
func TestBundleRedactsAndStillMatches(t *testing.T) {
	from := blameT0
	var samples []collector.ErrorSample
	for i := range 12 {
		samples = append(samples, collector.ErrorSample{Time: from.Add(time.Duration(i) * time.Minute), Service: "orders-service",
			Outbound: true, ServerAddress: "api.mockpay.test", HTTPStatus: 503,
			Message: "upstream unavailable charging 4111 1111 1111 1111 for jane@example.com, +44 20 7946 0958"})
	}
	b := &bundle.Bundle{
		Version: bundle.Version, From: from, To: from.Add(30 * time.Minute), Lookback: "1h0m0s", Now: from.Add(31 * time.Minute),
		State:         bundle.State{AnalysisRan: true, ErrorsSource: bundle.SourceOK, ErrorsSourceName: "signoz", TrafficSource: bundle.SourceNone},
		InternalHosts: []string{"orders-service"},
		Events: []event.Event{{ID: "changes-file:1", Time: from.Add(-20 * time.Minute), Kind: event.KindChange, Source: "changes-file",
			Service: "storefront", Title: "Deployed v3 by jane@example.com", Severity: event.SeverityInfo}},
		ErrorQueries: []bundle.ErrorQuery{{From: from, To: from.Add(30 * time.Minute), Samples: samples}},
	}
	live, err := replayBundle(b) // unredacted: what the live run saw
	if err != nil || live.Decision == nil {
		t.Fatalf("live analysis: %+v, %v", live, err)
	}
	v := summarize(*live.Decision)
	b.Verdict = &v

	path := filepath.Join(t.TempDir(), "b.json")
	warning, err := writeBundle(path, b, nil)
	if err != nil || warning != "" {
		t.Fatalf("writeBundle: warning %q, err %v", warning, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"jane@", "4111 1111", "7946 0958"} {
		if strings.Contains(string(data), raw) {
			t.Errorf("bundle keeps %q", raw)
		}
	}
	for _, placeholder := range []string{"[email]", "[card]", "[phone]"} {
		if !strings.Contains(string(data), placeholder) {
			t.Errorf("bundle has no %s: redaction did not change the inputs", placeholder)
		}
	}
	got, err := bundle.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.ReplayMatches == nil || !*got.ReplayMatches || *got.Verdict != v || v.Side != "EXTERNAL" {
		t.Errorf("verdict %+v, replay_matches %v: want the live EXTERNAL verdict, surviving redaction", got.Verdict, got.ReplayMatches)
	}
	saveBundleFixture(t, "redacted", data)
}

// mismatchSeed is an unredacted bundle like the one above, encoded: a seed
// for FuzzReplay that reaches the whole analysis.
func mismatchSeed(tb testing.TB) []byte {
	tb.Helper()
	from := blameT0
	var samples []collector.ErrorSample
	for i := range 12 {
		samples = append(samples, collector.ErrorSample{Time: from.Add(time.Duration(i) * time.Minute), Service: "orders-service",
			Outbound: true, ServerAddress: "api.mockpay.test", HTTPStatus: 503, Message: "upstream unavailable"})
	}
	b := &bundle.Bundle{
		Version: bundle.Version, From: from, To: from.Add(30 * time.Minute), Lookback: "1h0m0s", Now: from.Add(31 * time.Minute),
		State:         bundle.State{AnalysisRan: true, ErrorsSource: bundle.SourceOK, ErrorsSourceName: "signoz", TrafficSource: bundle.SourceNone},
		InternalHosts: []string{"orders-service"},
		ErrorQueries:  []bundle.ErrorQuery{{From: from, To: from.Add(30 * time.Minute), Samples: samples}},
	}
	data, err := bundle.Encode(b)
	if err != nil {
		tb.Fatal(err)
	}
	return data
}

// FuzzReplay decodes a bundle and runs the analysis on it, as `wasitus
// replay` will: whatever Decode accepts must replay without panicking.
func FuzzReplay(f *testing.F) {
	f.Add(mismatchSeed(f))
	f.Fuzz(func(t *testing.T, data []byte) {
		b, err := bundle.Decode(data)
		if err != nil {
			return
		}
		if _, err := replayBundle(b); err != nil {
			t.Fatalf("Decode accepted a bundle replay cannot use: %v", err)
		}
	})
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "b.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new" {
		t.Fatalf("content %q, %v", data, err)
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v after replacing a 0644 file, want 0600", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("left %d files in the directory, want only the bundle", len(entries))
	}
	if err := writeFileAtomic(filepath.Join(dir, "missing", "b.json"), []byte("x")); err == nil {
		t.Error("no error writing into a missing directory")
	}
}

func TestSourceStateAndDescribe(t *testing.T) {
	for _, tt := range []struct {
		used, failed bool
		want         string
	}{{true, false, bundle.SourceOK}, {true, true, bundle.SourceOK}, {false, true, bundle.SourceFailed}, {false, false, bundle.SourceNone}} {
		if got := sourceState(tt.used, tt.failed); got != tt.want {
			t.Errorf("sourceState(%v, %v) = %q, want %q", tt.used, tt.failed, got, tt.want)
		}
	}
	got := describe(bundle.Verdict{Side: "OUR_SIDE", Cause: "change", Confidence: "high", ChangeID: "github:a/b:pr:1"})
	if want := "OUR_SIDE / change (high) blaming github:a/b:pr:1"; got != want {
		t.Errorf("describe = %q, want %q", got, want)
	}
	if got := describe(bundle.Verdict{Side: "UNKNOWN", Confidence: "low"}); got != "UNKNOWN (low)" {
		t.Errorf("describe = %q", got)
	}
}

// TestBundleWarnsAboutRulesFile: the rules file is the one part of a bundle
// that is not redacted, so writing it warns, on stderr only and without
// changing the exit code. No bundle, or no rules, gives no warning.
func TestBundleWarnsAboutRulesFile(t *testing.T) {
	const rules = "# owner: jane@example.com\n- {id: mine, class: code, match: {any: [{message_contains: mine}]}}\n"
	tests := []struct {
		name          string
		rules, bundle bool
		fail          bool // the bundle cannot be written
		want          bool
	}{
		{"rules in a bundle", true, true, false, true},
		{"a bundle without rules", false, true, false, false},
		{"rules without a bundle", true, false, false, false},
		{"the bundle was not written", true, true, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, path := changesOnly(t), filepath.Join(t.TempDir(), "b.json")
			if tt.rules {
				write(t, filepath.Join(filepath.Dir(cfg), "rules.yaml"), rules)
				data, err := os.ReadFile(cfg)
				if err != nil {
					t.Fatal(err)
				}
				write(t, cfg, string(data)+"rules_file: rules.yaml\n")
			}
			args := []string{"timeline", "--config", cfg, "--from", "2026-11-26T09:00:00Z", "--to", "2026-11-26T09:30:00Z"}
			wantCode := exitOK
			if tt.fail {
				path, wantCode = filepath.Join(filepath.Dir(path), "missing-dir", "b.json"), exitError
			}
			if tt.bundle {
				args = append(args, "--bundle", path)
			}
			code, out, errOut := runCLI(args...)
			if code != wantCode {
				t.Fatalf("exit %d, want %d; stderr %q", code, wantCode, errOut)
			}
			if got := strings.Count(errOut, "warning: "+rulesInBundle); got != 1 && tt.want || got != 0 && !tt.want {
				t.Errorf("the warning appears %d times, want it: %v; stderr %q", got, tt.want, errOut)
			}
			if strings.Contains(out, rulesInBundle) {
				t.Errorf("the warning is on stdout:\n%s", out)
			}
			if !tt.want {
				return
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), "jane@example.com") {
				t.Error("the rules are not stored as written, so the warning is wrong")
			}
		})
	}
}
