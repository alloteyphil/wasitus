package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/redact"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// recorder keeps every answer the analysis read from its error and traffic
// sources, for an evidence bundle (ADR-0017).
type recorder struct {
	errors  []bundle.ErrorQuery
	traffic []bundle.TrafficQuery
}

// wrap returns src with its error and traffic sources recording into r.
func (r *recorder) wrap(src analysisSources) analysisSources {
	if src.Errors != nil {
		src.Errors = recordingErrors{ErrorSource: src.Errors, rec: r}
	}
	if src.Traffic != nil {
		src.Traffic = recordingTraffic{TrafficSource: src.Traffic, rec: r}
	}
	return src
}

type recordingErrors struct {
	collector.ErrorSource
	rec *recorder
}

func (s recordingErrors) ErrorSamples(ctx context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	samples, warnings, err := s.ErrorSource.ErrorSamples(ctx, w)
	// Copies: the bundle is redacted in place later, and the live run must
	// keep its own data.
	q := bundle.ErrorQuery{From: w.From, To: w.To, Samples: slices.Clone(samples), Warnings: slices.Clone(warnings),
		Truncated: errors.Is(err, collector.ErrTruncated)}
	if err != nil {
		q.Error = err.Error()
	}
	s.rec.errors = append(s.rec.errors, q)
	return samples, warnings, err
}

type recordingTraffic struct {
	collector.TrafficSource
	rec *recorder
}

func (s recordingTraffic) TrafficBuckets(ctx context.Context, w event.Window, step time.Duration) (map[string][]collector.TrafficBucket, []string, error) {
	buckets, warnings, err := s.TrafficSource.TrafficBuckets(ctx, w, step)
	q := bundle.TrafficQuery{From: w.From, To: w.To, Step: step.String(), Buckets: buckets, Warnings: slices.Clone(warnings)}
	if err != nil {
		q.Error = err.Error()
	}
	s.rec.traffic = append(s.rec.traffic, q)
	return buckets, warnings, err
}

// bundleRun is what a timeline run hands over to build its bundle.
type bundleRun struct {
	win         event.Window
	ac          analysisConfig
	now         time.Time
	src         analysisSources // as the analysis saw them, before recording
	st          runState
	analysisRan bool
	rec         *recorder
	events      []event.Event
	userRules   []byte
	analysis    analysisResult
	failures    []collector.Failure
}

// newBundle builds the bundle, not yet redacted.
func newBundle(r bundleRun) *bundle.Bundle {
	b := &bundle.Bundle{
		Version:  bundle.Version,
		Wasitus:  bundle.Tool{Version: toolVersion(), Commit: buildCommit()},
		From:     r.win.From,
		To:       r.win.To,
		Lookback: r.ac.Lookback.String(),
		Now:      r.now,
		State: bundle.State{
			AnalysisRan:       r.analysisRan,
			ErrorsSource:      sourceState(r.src.Errors != nil, r.st.ErrorsFailed),
			TrafficSource:     sourceState(r.src.Traffic != nil, r.st.TrafficFailed),
			ChangesFailed:     r.st.Collected.Changes,
			StatusPagesFailed: r.st.Collected.StatusPages,
			ExpiryFailed:      r.st.Collected.Expiry,
			ProbesFailed:      r.st.Collected.Probes,
			NoChangeSource:    r.st.NoChangeSource,
			NoClientSpans:     r.st.NoClientSpans,
			ExpiryConfigured:  r.src.Expiry != nil,
			ProbesConfigured:  r.src.Probes != nil,
		},
		InternalHosts: r.analysis.InternalHosts,
		Rules:         string(r.userRules),
		Events:        slices.Clone(r.events),
	}
	if r.src.Errors != nil {
		b.State.ErrorsSourceName = r.src.Errors.Name()
	}
	if r.src.Traffic != nil {
		b.State.TrafficSourceName = r.src.Traffic.Name()
	}
	if b.InternalHosts == nil {
		b.InternalHosts = r.ac.InternalHosts // no analysis ran: the config's own
	}
	if r.rec != nil {
		b.ErrorQueries, b.TrafficQueries = r.rec.errors, r.rec.traffic
	}
	if r.src.Probes != nil {
		b.Probes = bundle.FromProbeHistories(r.src.Probes.Histories())
	}
	if r.src.Expiry != nil {
		b.Expiries = bundle.FromExpiryFindings(r.src.Expiry.Findings())
	}
	for _, f := range r.failures {
		b.Failures = append(b.Failures, f.Error())
	}
	if r.analysis.Decision != nil {
		v := summarize(*r.analysis.Decision)
		b.Verdict = &v
	}
	return b
}

// sourceState is a bundle source state: ok when the analysis read the
// source, failed when one is configured but was left out.
func sourceState(used, failed bool) string {
	switch {
	case used:
		return bundle.SourceOK
	case failed:
		return bundle.SourceFailed
	}
	return bundle.SourceNone
}

// summarize is the part of a verdict a replay must reproduce.
func summarize(v verdict.Result) bundle.Verdict {
	s := bundle.Verdict{Side: string(v.Side), Cause: string(v.Cause), Confidence: string(v.Confidence)}
	if v.Change != nil {
		s.ChangeID = v.Change.Change.ID
	}
	return s
}

// replayBundle runs the analysis on a bundle's recorded inputs, as the run
// that wrote it did. The result is empty when that run did no analysis.
func replayBundle(b *bundle.Bundle) (analysisResult, error) {
	if !b.State.AnalysisRan {
		return analysisResult{}, nil
	}
	lookback, err := time.ParseDuration(b.Lookback)
	if err != nil {
		return analysisResult{}, fmt.Errorf("bundle lookback: %w", err)
	}
	src := analysisSources{Errors: b.ErrorSource(), Traffic: b.TrafficSource(), Now: b.Now}
	// Only when configured: a nil pointer in an interface is not nil.
	if p := b.ProbeSource(); p != nil {
		src.Probes = p
	}
	if e := b.ExpirySource(); e != nil {
		src.Expiry = e
	}
	st := runState{
		Collected: verdict.Missing{Changes: b.State.ChangesFailed, StatusPages: b.State.StatusPagesFailed,
			Expiry: b.State.ExpiryFailed, Probes: b.State.ProbesFailed},
		ErrorsFailed:   b.State.ErrorsSource == bundle.SourceFailed,
		TrafficFailed:  b.State.TrafficSource == bundle.SourceFailed,
		NoChangeSource: b.State.NoChangeSource,
		NoClientSpans:  b.State.NoClientSpans,
	}
	ac := analysisConfig{Lookback: lookback, InternalHosts: b.InternalHosts}
	win := event.Window{From: b.From, To: b.To}
	return analyzeIncident(context.Background(), src, st, ac, []byte(b.Rules), win, b.Events), nil
}

// rulesInBundle warns that a bundle holds the user's rules, which redaction
// does not touch at all: replay needs them exactly as the run used them
// (ADR-0017).
const rulesInBundle = "bundle: it contains your rules_file as written, not redacted; read your rules before you share the bundle"

// writeBundle redacts b, replays the redacted copy as a reader would get it
// (encoded and decoded), records whether the verdict matches, and writes it
// to path. It returns a warning when the replay differs.
func writeBundle(path string, b *bundle.Bundle, userRules []byte) (warning string, err error) {
	rs, err := fingerprint.LoadRules(userRules, fingerprint.Options{})
	if err != nil {
		return "", fmt.Errorf("rules: %w", err)
	}
	b.Redact(redact.New(), rs.AttrKeys())
	if b.Verdict != nil {
		data, err := bundle.Encode(b)
		if err != nil {
			return "", err
		}
		reread, err := bundle.Decode(data)
		if err != nil {
			return "", fmt.Errorf("read back: %w", err)
		}
		res, err := replayBundle(reread)
		if err != nil {
			return "", err
		}
		var replayed bundle.Verdict
		if res.Decision != nil {
			replayed = summarize(*res.Decision)
		}
		matches := replayed == *b.Verdict
		b.ReplayMatches = &matches
		if !matches {
			b.Replayed = &replayed
			warning = fmt.Sprintf("bundle: replaying the redacted bundle gives %s, the run gave %s; "+
				"redaction changed what the analysis read (recorded as replay_matches: false)",
				describe(replayed), describe(*b.Verdict))
		}
	}
	data, err := bundle.Encode(b)
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, data); err != nil {
		return "", err
	}
	return warning, nil
}

// writeFileAtomic writes data to a new file next to path, mode 0600 (a
// bundle is redacted but still names services and hosts), then renames it
// over path: a failed write leaves no partial bundle, and an existing file
// with a wider mode is replaced, not reused.
func writeFileAtomic(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	// Flush before the rename, so a crash cannot leave an empty bundle
	// under the final name.
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readBuildInfo is a variable so tests can stand in for an installed build.
var readBuildInfo = debug.ReadBuildInfo

// toolVersion is the version this binary reports and writes into bundles.
func toolVersion() string {
	info, _ := readBuildInfo()
	return resolveVersion(version, info)
}

// resolveVersion picks the version set by the release tooling, else the module
// version of a `go install ...@version` build, without its "v" so it reads like
// a release. A checksum marks a module that was downloaded. A build from a
// checkout or a vendor directory has none and stays devVersion, even where Go
// records a version: the code may differ from that release.
func resolveVersion(set string, info *debug.BuildInfo) string {
	if set != devVersion || info == nil || info.Main.Sum == "" {
		return set
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

// buildCommit is the commit this binary was built from, "+dirty" when the
// working tree had changes; "" when the build did not record it.
func buildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var rev, dirty string
	for _, s := range info.Settings {
		switch {
		case s.Key == "vcs.revision":
			rev = s.Value
		case s.Key == "vcs.modified" && s.Value == "true":
			dirty = "+dirty"
		}
	}
	if rev == "" {
		return ""
	}
	return rev + dirty
}

// describe is a verdict in one phrase, for the mismatch warning.
func describe(v bundle.Verdict) string {
	s := v.Side
	if v.Cause != "" {
		s += " / " + v.Cause
	}
	s += " (" + v.Confidence + ")"
	if v.ChangeID != "" {
		s += " blaming " + v.ChangeID
	}
	return s
}
