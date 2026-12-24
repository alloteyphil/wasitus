package main

import (
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/collector/expiry"
	"github.com/alloteyphil/wasitus/internal/collector/probe"
	"github.com/alloteyphil/wasitus/internal/collector/signoz"
	"github.com/alloteyphil/wasitus/internal/collector/statuspage"
	"github.com/alloteyphil/wasitus/internal/config"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// runState is what a run knew about its sources beyond the data they
// returned: which collectors failed, and which kinds of source exist
// (ADR-0017 decision 1). analyzeIncident reads these facts only from here,
// so a replay can pass in the recorded ones: failure text, once redacted,
// could not rebuild them.
type runState struct {
	// Collected says which sources failed during collection: a change source
	// (GitHub, changes file), status pages, expiry checks or probes. Its
	// Errors, Traffic and BaselineErrors fields are not read; the analysis
	// sets those itself.
	Collected verdict.Missing
	// ErrorsFailed means an error source is configured but unusable (its
	// collector already failed with bad credentials). The verdict then reads
	// the errors as missing, not as "no error source".
	ErrorsFailed bool
	// TrafficFailed means a traffic source is configured but none is usable
	// (each failed with bad credentials). The verdict then reads traffic as
	// missing, not as "no surge".
	TrafficFailed bool
	// NoChangeSource means no change source (GitHub, changes file) is
	// configured, so "no change before the incident" is unknown.
	NoChangeSource bool
	// NoClientSpans means the error source returns only logs, so nothing
	// shows which host a failed call went to (ADR-0024).
	NoClientSpans bool
}

// newRunState works out the run state from the config, the built collectors
// and the collection failures.
func newRunState(cfg *config.Config, b builtSources, failures []collector.Failure) runState {
	return runState{
		Collected: verdict.Missing{
			Changes:     changeSourceFailed(failures),
			StatusPages: sourceFailed(failures, statuspage.Source),
			Expiry:      sourceFailed(failures, expiry.Source),
			Probes:      sourceFailed(failures, probe.Source),
		},
		ErrorsFailed:   b.signozUnusable(failures),
		TrafficFailed:  b.trafficUnusable(failures),
		NoChangeSource: cfg.Sources.GitHub == nil && cfg.Sources.ChangesFile == "",
		NoClientSpans:  collector.LogsOnly(b.analysisSources(failures).Errors),
	}
}

// shouldAnalyze reports whether there is anything to analyse: a usable
// error or traffic source, or one that failed (the verdict then says what
// is missing).
func shouldAnalyze(src analysisSources, st runState) bool {
	return src.Errors != nil || src.Traffic != nil || st.ErrorsFailed || st.TrafficFailed
}

// analysisConfig is the part of the config the analysis reads. A replay
// builds one from a bundle instead of a config file.
type analysisConfig struct {
	Lookback time.Duration
	// InternalHosts are the hosts the config names as ours: each service's
	// telemetry name, then internal_hosts (which may name a whole domain,
	// ".corp.example"). collectInternalHosts adds the services seen in the
	// data. A replay passes the run's final list, which gives the same set.
	InternalHosts []string
}

// newAnalysisConfig takes the analysis settings from cfg. A service name is
// trimmed and must not be empty or start with a dot; an internal_hosts entry
// is trimmed and must not be empty.
func newAnalysisConfig(cfg *config.Config) analysisConfig {
	ac := analysisConfig{Lookback: cfg.Lookback}
	for _, svc := range cfg.Services {
		if svc = strings.TrimSpace(svc); svc != "" && !strings.HasPrefix(svc, ".") {
			ac.InternalHosts = append(ac.InternalHosts, svc)
		}
	}
	for _, h := range cfg.InternalHosts {
		if h = strings.TrimSpace(h); h != "" {
			ac.InternalHosts = append(ac.InternalHosts, h)
		}
	}
	return ac
}

// signozUnusable reports whether SigNoz is configured but its collector
// already failed fatally (bad credentials).
func (b builtSources) signozUnusable(failures []collector.Failure) bool {
	return b.signoz != nil && hasFatalFailure(failures, signoz.Source, signozFatal)
}

// trafficUnusable reports whether a traffic backend (SigNoz, Prometheus) is
// configured but analysisSources leaves traffic out, because each failed
// fatally. Derived from analysisSources, so the two cannot drift apart.
func (b builtSources) trafficUnusable(failures []collector.Failure) bool {
	return (b.signoz != nil || b.prometheus != nil) && b.analysisSources(failures).Traffic == nil
}
