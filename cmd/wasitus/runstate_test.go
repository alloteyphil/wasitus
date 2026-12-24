package main

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/collector/changesfile"
	"github.com/alloteyphil/wasitus/internal/collector/expiry"
	"github.com/alloteyphil/wasitus/internal/collector/loki"
	"github.com/alloteyphil/wasitus/internal/collector/probe"
	"github.com/alloteyphil/wasitus/internal/collector/prometheus"
	"github.com/alloteyphil/wasitus/internal/collector/signoz"
	"github.com/alloteyphil/wasitus/internal/collector/statuspage"
	"github.com/alloteyphil/wasitus/internal/config"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

func TestNewRunState(t *testing.T) {
	sz, err := signoz.New("http://signoz.test", "key", nil)
	if err != nil {
		t.Fatal(err)
	}
	withChanges := &config.Config{Sources: config.Sources{ChangesFile: "changes.yaml"}}
	fatal := collector.Failure{Collector: signoz.Source, Err: fmt.Errorf("alerts: %w", signoz.ErrUnauthorized)}
	prom, err := prometheus.New(prometheus.Options{URL: "http://prometheus.test"}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	lk, err := loki.New(loki.Options{URL: "http://loki.test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lokiFatal := collector.Failure{Collector: loki.Source, Err: fmt.Errorf("query: %w", loki.ErrUnauthorized)}
	promFatal := collector.Failure{Collector: prometheus.Source, Err: fmt.Errorf("alerts: %w", prometheus.ErrUnauthorized)}
	tests := []struct {
		name     string
		cfg      *config.Config
		built    builtSources
		failures []collector.Failure
		want     runState
	}{
		{
			name: "nothing failed, no change source",
			cfg:  &config.Config{}, built: builtSources{signoz: sz},
			want: runState{NoChangeSource: true},
		},
		{
			name: "signoz unauthorized: errors and traffic failed, not absent",
			cfg:  withChanges, built: builtSources{signoz: sz},
			failures: []collector.Failure{fatal},
			want:     runState{ErrorsFailed: true, TrafficFailed: true},
		},
		{
			name: "signoz unauthorized, prometheus serves traffic",
			cfg:  withChanges, built: builtSources{signoz: sz, prometheus: prom},
			failures: []collector.Failure{fatal},
			want:     runState{ErrorsFailed: true},
		},
		{
			name: "prometheus unauthorized, signoz serves traffic",
			cfg:  withChanges, built: builtSources{signoz: sz, prometheus: prom},
			failures: []collector.Failure{promFatal},
			want:     runState{},
		},
		{
			name: "prometheus only, unauthorized: traffic failed",
			cfg:  withChanges, built: builtSources{prometheus: prom},
			failures: []collector.Failure{promFatal},
			want:     runState{TrafficFailed: true},
		},
		{
			name: "both unauthorized",
			cfg:  withChanges, built: builtSources{signoz: sz, prometheus: prom},
			failures: []collector.Failure{fatal, promFatal},
			want:     runState{ErrorsFailed: true, TrafficFailed: true},
		},
		{
			name: "prometheus failure that is not fatal",
			cfg:  withChanges, built: builtSources{prometheus: prom},
			failures: []collector.Failure{{Collector: prometheus.Source, Err: errors.New("bad gateway")}},
			want:     runState{},
		},
		{
			name: "signoz failure that is not fatal",
			cfg:  withChanges, built: builtSources{signoz: sz},
			failures: []collector.Failure{{Collector: signoz.Source, Err: errors.New("timeout")}},
			want:     runState{},
		},
		{
			name: "loki gives logs only",
			cfg:  withChanges, built: builtSources{loki: lk},
			want: runState{NoClientSpans: true},
		},
		{
			// Errors are missing, not logs only; traffic was never configured,
			// and no change source failed.
			name: "loki unauthorized",
			cfg:  withChanges, built: builtSources{loki: lk},
			failures: []collector.Failure{lokiFatal},
			want:     runState{ErrorsFailed: true},
		},
		{
			name: "loki unauthorized, prometheus serves traffic",
			cfg:  withChanges, built: builtSources{loki: lk, prometheus: prom},
			failures: []collector.Failure{lokiFatal},
			want:     runState{ErrorsFailed: true},
		},
		{
			name: "prometheus unauthorized, loki serves errors",
			cfg:  withChanges, built: builtSources{loki: lk, prometheus: prom},
			failures: []collector.Failure{promFatal},
			want:     runState{TrafficFailed: true, NoClientSpans: true},
		},
		{
			name: "loki failure that is not fatal",
			cfg:  withChanges, built: builtSources{loki: lk},
			failures: []collector.Failure{{Collector: loki.Source, Err: errors.New("timeout")}},
			want:     runState{NoClientSpans: true},
		},
		{
			name: "a fatal-looking failure without signoz configured",
			cfg:  withChanges, built: builtSources{},
			failures: []collector.Failure{fatal},
			want:     runState{},
		},
		{
			name: "collection failures by source",
			cfg:  withChanges, built: builtSources{},
			failures: []collector.Failure{
				{Collector: changesfile.Source, Err: errors.New("parse")},
				{Collector: statuspage.Source, Err: errors.New("down")},
				{Collector: expiry.Source, Err: errors.New("dns")},
				{Collector: probe.Source, Err: errors.New("no history")},
			},
			want: runState{Collected: verdict.Missing{Changes: true, StatusPages: true, Expiry: true, Probes: true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := newRunState(tt.cfg, tt.built, tt.failures); got != tt.want {
				t.Errorf("newRunState = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestShouldAnalyze(t *testing.T) {
	src := fakeSource{name: "fake"}
	tests := []struct {
		name string
		src  analysisSources
		st   runState
		want bool
	}{
		{"no source", analysisSources{}, runState{}, false},
		{"errors", analysisSources{Errors: src}, runState{}, true},
		{"traffic only", analysisSources{Traffic: src}, runState{}, true},
		{"error source failed", analysisSources{}, runState{ErrorsFailed: true}, true},
		{"traffic source failed", analysisSources{}, runState{TrafficFailed: true}, true},
	}
	for _, tt := range tests {
		if got := shouldAnalyze(tt.src, tt.st); got != tt.want {
			t.Errorf("%s: shouldAnalyze = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// A nil *expiry.Collector or *probe.Collector stored in the interface fields
// would make them non-nil, and the analysis would read an unconfigured
// source.
func TestAnalysisSourcesLeavesUnconfiguredNil(t *testing.T) {
	src := builtSources{}.analysisSources(nil)
	if src.Expiry != nil || src.Probes != nil || src.Errors != nil || src.Traffic != nil {
		t.Errorf("unconfigured sources not nil: %+v", src)
	}
	if exp, _ := expiries(src, event.Window{From: blameT0, To: blameT0.Add(15 * time.Minute)}); exp != nil {
		t.Errorf("expiries from no expiry source: %v", exp)
	}
	if h := probeHistories(src.Probes); h != nil {
		t.Errorf("probe histories from no probe source: %v", h)
	}
}

func TestAnalysisSourcesSkipsUnusableSigNoz(t *testing.T) {
	sz, err := signoz.New("http://signoz.test", "key", nil)
	if err != nil {
		t.Fatal(err)
	}
	b := builtSources{signoz: sz}
	if src := b.analysisSources(nil); src.Errors == nil || src.Traffic == nil {
		t.Errorf("usable signoz not used: %+v", src)
	}
	fatal := []collector.Failure{{Collector: signoz.Source, Err: signoz.ErrForbidden}}
	if src := b.analysisSources(fatal); src.Errors != nil || src.Traffic != nil {
		t.Errorf("unusable signoz still used: %+v", src)
	}
}
