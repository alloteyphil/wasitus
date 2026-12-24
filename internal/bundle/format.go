package bundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

// Version is the bundle format this build writes and reads.
const Version = 1

// Source states (State.ErrorsSource, State.TrafficSource).
const (
	SourceNone   = "none"   // not configured
	SourceFailed = "failed" // configured but unusable (bad credentials)
	SourceOK     = "ok"     // read; its answers are in the bundle
)

// Bundle is one evidence bundle: what one timeline run's analysis read, and
// the verdict it gave (ADR-0017). Its free text is redacted before it is
// written (Redact).
type Bundle struct {
	Version int    `json:"bundle_version"`
	Wasitus Tool   `json:"wasitus"`
	Header  Header `json:"header"`

	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Lookback string    `json:"lookback"` // a Go duration, "1h0m0s"
	Now      time.Time `json:"now"`

	State         State    `json:"state"`
	InternalHosts []string `json:"internal_hosts"`
	Rules         string   `json:"rules,omitempty"` // the user rules file, if any

	Events         []event.Event  `json:"events"`
	ErrorQueries   []ErrorQuery   `json:"error_queries,omitempty"`
	TrafficQueries []TrafficQuery `json:"traffic_queries,omitempty"`
	Probes         []ProbeHistory `json:"probes,omitempty"`
	Expiries       []Expiry       `json:"expiries,omitempty"`
	Failures       []string       `json:"failures,omitempty"` // the run's collection failures, redacted
	Verdict        *Verdict       `json:"verdict,omitempty"`  // nil when no analysis ran
	ReplayMatches  *bool          `json:"replay_matches,omitempty"`
	Replayed       *Verdict       `json:"replayed,omitempty"` // set when ReplayMatches is false
	Notes          []string       `json:"notes,omitempty"`
}

// Tool is the wasitus build that wrote the bundle.
type Tool struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
}

// State is what the run knew about its sources beyond their answers.
type State struct {
	AnalysisRan       bool   `json:"analysis_ran"` // false: no source to analyse, or the run timed out
	ErrorsSource      string `json:"errors_source"`
	ErrorsSourceName  string `json:"errors_source_name,omitempty"`
	TrafficSource     string `json:"traffic_source"`
	TrafficSourceName string `json:"traffic_source_name,omitempty"`
	ChangesFailed     bool   `json:"changes_failed,omitempty"`
	StatusPagesFailed bool   `json:"status_pages_failed,omitempty"`
	ExpiryFailed      bool   `json:"expiry_failed,omitempty"`
	ProbesFailed      bool   `json:"probes_failed,omitempty"`
	NoChangeSource    bool   `json:"no_change_source,omitempty"`
	// NoClientSpans: the error source returned only logs (ADR-0024).
	NoClientSpans bool `json:"no_client_spans,omitempty"`
	// Configured, even with nothing found: an expiry source makes the
	// analysis work out whether the window reaches now.
	ExpiryConfigured bool `json:"expiry_configured,omitempty"`
	ProbesConfigured bool `json:"probes_configured,omitempty"`
}

// ErrorQuery is one ErrorSamples call and its answer.
type ErrorQuery struct {
	From     time.Time               `json:"from"`
	To       time.Time               `json:"to"`
	Samples  []collector.ErrorSample `json:"samples"`
	Warnings []string                `json:"warnings,omitempty"`
	Error    string                  `json:"error,omitempty"` // set when the query failed
	// Truncated means Error is collector.ErrTruncated: Samples are usable
	// but not every error.
	Truncated bool `json:"truncated,omitempty"`
}

// TrafficQuery is one TrafficBuckets call and its answer.
type TrafficQuery struct {
	From     time.Time                            `json:"from"`
	To       time.Time                            `json:"to"`
	Step     string                               `json:"step"` // a Go duration
	Buckets  map[string][]collector.TrafficBucket `json:"buckets"`
	Warnings []string                             `json:"warnings,omitempty"`
	Error    string                               `json:"error,omitempty"`
}

// ProbeHistory is the part of a probe history the analysis reads.
type ProbeHistory struct {
	Provider string     `json:"provider"`
	Target   string     `json:"target"`
	Hosts    []string   `json:"hosts,omitempty"`
	First    time.Time  `json:"first"`
	Steps    []int8     `json:"steps"` // probe.StepValue
	Runs     []ProbeRun `json:"runs,omitempty"`
	Failed   bool       `json:"failed,omitempty"`
}

// ProbeRun is one stretch of failing probes.
type ProbeRun struct {
	Start          time.Time  `json:"start"`
	End            *time.Time `json:"end,omitempty"`
	AlreadyFailing bool       `json:"already_failing,omitempty"`
}

// Expiry is the part of an expiry finding the analysis reads.
type Expiry struct {
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject"`
	Expires   time.Time `json:"expires"`
	CheckedAt time.Time `json:"checked_at"`
}

// Verdict is what a replay must reproduce: the side, cause and confidence,
// and the blamed change by event ID (its title is redacted).
type Verdict struct {
	Side       string `json:"side"`
	Cause      string `json:"cause,omitempty"`
	Confidence string `json:"confidence"`
	ChangeID   string `json:"change_id,omitempty"`
}

// Header lists what the bundle contains that redaction keeps (ADR-0017
// decision 4), so whoever shares it sees what they share.
type Header struct {
	Note           string   `json:"note"`
	Services       []string `json:"services,omitempty"`
	Hosts          []string `json:"hosts,omitempty"`
	IPAddresses    []string `json:"ip_addresses,omitempty"`
	Repositories   []string `json:"repositories,omitempty"`
	Providers      []string `json:"providers,omitempty"`
	ProbeTargets   []string `json:"probe_targets,omitempty"`
	ExpirySubjects []string `json:"expiry_subjects,omitempty"`
	TrafficVolumes bool     `json:"traffic_volumes"`
	RulesFile      bool     `json:"rules_file"` // the user rules file is included as written
}

// Encode writes b as compact JSON: a bundle's traffic baseline alone can hold
// tens of thousands of buckets, and indenting about doubles the size. Read it
// with jq; Decode reads indented JSON too.
func Encode(b *Bundle) ([]byte, error) {
	data, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("encode bundle: %w", err)
	}
	return append(data, '\n'), nil
}

// ErrVersion is returned for a bundle written in a format this build does
// not read.
var ErrVersion = errors.New("unsupported bundle version")

// Decode reads a bundle. It refuses unknown fields and a version other than
// Version, and checks what replay relies on.
func Decode(data []byte) (*Bundle, error) {
	var probe struct {
		Version *int `json:"bundle_version"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("decode bundle: %w", err)
	}
	if probe.Version == nil {
		return nil, errors.New("decode bundle: no bundle_version: not an evidence bundle")
	}
	if *probe.Version != Version {
		return nil, fmt.Errorf("decode bundle: %w %d (this build reads %d)", ErrVersion, *probe.Version, Version)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var b Bundle
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("decode bundle: %w", err)
	}
	if err := b.check(); err != nil {
		return nil, fmt.Errorf("decode bundle: %w", err)
	}
	return &b, nil
}

// maxLookback bounds a bundle's lookback as config bounds it, so a replay
// never runs on a state no live run can produce.
const maxLookback = 24 * time.Hour

// check validates the fields replay parses or relies on, and refuses states
// no live run can produce.
func (b *Bundle) check() error {
	if b.From.IsZero() || b.To.IsZero() || b.Now.IsZero() {
		return errors.New("window: from, to and now must be set")
	}
	if !b.To.After(b.From) {
		return errors.New("window: to is not after from")
	}
	lookback, err := time.ParseDuration(b.Lookback)
	if err != nil {
		return fmt.Errorf("lookback: %w", err)
	}
	if lookback < 0 || lookback > maxLookback {
		return fmt.Errorf("lookback %s: want 0 to %s", lookback, maxLookback)
	}
	for _, e := range b.Events {
		if err := e.Validate(); err != nil {
			return err
		}
	}
	for _, s := range []string{b.State.ErrorsSource, b.State.TrafficSource} {
		switch s {
		case SourceNone, SourceFailed, SourceOK:
		default:
			return fmt.Errorf("source state %q: want none, failed or ok", s)
		}
	}
	if b.State.NoClientSpans && b.State.ErrorsSource != SourceOK {
		return fmt.Errorf("no_client_spans is set, but errors_source is %q, not ok", b.State.ErrorsSource)
	}
	for i, q := range b.TrafficQueries {
		if d, err := time.ParseDuration(q.Step); err != nil || d <= 0 {
			return fmt.Errorf("traffic query %d: step %q is not a positive duration", i, q.Step)
		}
	}
	return nil
}
