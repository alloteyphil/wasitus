package bundle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/collector/expiry"
	"github.com/alloteyphil/wasitus/internal/collector/probe"
	"github.com/alloteyphil/wasitus/internal/event"
)

// ErrNotRecorded is returned for a query the bundle holds no answer to. The
// analysis then reads that input as missing, never as "nothing found".
var ErrNotRecorded = errors.New("not recorded in the bundle")

// ErrorSource returns the recorded error-sample answers, or nil when the run
// had no usable error source.
func (b *Bundle) ErrorSource() collector.ErrorSource {
	if b.State.ErrorsSource != SourceOK {
		return nil
	}
	return errorSource{name: b.State.ErrorsSourceName, queries: b.ErrorQueries}
}

// TrafficSource returns the recorded traffic answers, or nil when the run
// had no usable traffic source.
func (b *Bundle) TrafficSource() collector.TrafficSource {
	if b.State.TrafficSource != SourceOK {
		return nil
	}
	return trafficSource{name: b.State.TrafficSourceName, queries: b.TrafficQueries}
}

type errorSource struct {
	name    string
	queries []ErrorQuery
}

func (s errorSource) Name() string { return s.name }

func (s errorSource) ErrorSamples(_ context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	for _, q := range s.queries {
		if q.From.Equal(w.From) && q.To.Equal(w.To) {
			if q.Truncated {
				return q.Samples, q.Warnings, collector.ErrTruncated
			}
			return q.Samples, q.Warnings, answerErr(q.Error)
		}
	}
	return nil, nil, fmt.Errorf("error samples %s to %s: %w", w.From.Format(time.RFC3339), w.To.Format(time.RFC3339), ErrNotRecorded)
}

type trafficSource struct {
	name    string
	queries []TrafficQuery
}

func (s trafficSource) Name() string { return s.name }

func (s trafficSource) TrafficBuckets(_ context.Context, w event.Window, step time.Duration) (map[string][]collector.TrafficBucket, []string, error) {
	for _, q := range s.queries {
		if d, err := time.ParseDuration(q.Step); err == nil && d == step && q.From.Equal(w.From) && q.To.Equal(w.To) {
			return q.Buckets, q.Warnings, answerErr(q.Error)
		}
	}
	return nil, nil, fmt.Errorf("traffic %s to %s every %s: %w", w.From.Format(time.RFC3339), w.To.Format(time.RFC3339), step, ErrNotRecorded)
}

// answerErr turns a recorded failure back into an error.
func answerErr(text string) error {
	if text == "" {
		return nil
	}
	return errors.New(text)
}

// ProbeSource holds recorded probe histories; it has the method the analysis
// reads from a *probe.Collector.
type ProbeSource struct{ histories []ProbeHistory }

// Histories returns the recorded histories.
func (p *ProbeSource) Histories() []probe.History {
	var out []probe.History
	for _, h := range p.histories {
		ph := probe.History{
			Target: probe.Target{Provider: h.Provider, Target: h.Target, Hosts: h.Hosts},
			First:  h.First, Failed: h.Failed, Steps: make([]probe.StepValue, len(h.Steps)),
		}
		for i, s := range h.Steps {
			ph.Steps[i] = probe.StepValue(s)
		}
		for _, r := range h.Runs {
			ph.Runs = append(ph.Runs, probe.Run{Start: r.Start, End: r.End, AlreadyFailing: r.AlreadyFailing})
		}
		out = append(out, ph)
	}
	return out
}

// ProbeSource returns the recorded probes, or nil when the run had none
// configured.
func (b *Bundle) ProbeSource() *ProbeSource {
	if !b.State.ProbesConfigured {
		return nil
	}
	return &ProbeSource{histories: b.Probes}
}

// ExpirySource holds recorded expiry findings; it has the method the
// analysis reads from an *expiry.Collector.
type ExpirySource struct{ findings []Expiry }

// Findings returns the recorded findings.
func (e *ExpirySource) Findings() []expiry.Finding {
	var out []expiry.Finding
	for _, f := range e.findings {
		out = append(out, expiry.Finding{Kind: expiry.Kind(f.Kind), Subject: f.Subject, Expires: f.Expires, CheckedAt: f.CheckedAt})
	}
	return out
}

// ExpirySource returns the recorded expiry findings, or nil when the run had
// no expiry checks configured.
func (b *Bundle) ExpirySource() *ExpirySource {
	if !b.State.ExpiryConfigured {
		return nil
	}
	return &ExpirySource{findings: b.Expiries}
}

// FromProbeHistories keeps the part of each history the analysis reads.
func FromProbeHistories(in []probe.History) []ProbeHistory {
	var out []ProbeHistory
	for _, h := range in {
		ph := ProbeHistory{Provider: h.Provider, Target: h.Target.Target, Hosts: h.Hosts, First: h.First,
			Failed: h.Failed, Steps: make([]int8, len(h.Steps))}
		for i, s := range h.Steps {
			ph.Steps[i] = int8(s)
		}
		for _, r := range h.Runs {
			ph.Runs = append(ph.Runs, ProbeRun{Start: r.Start, End: r.End, AlreadyFailing: r.AlreadyFailing})
		}
		out = append(out, ph)
	}
	return out
}

// FromExpiryFindings keeps the part of each finding the analysis reads.
func FromExpiryFindings(in []expiry.Finding) []Expiry {
	var out []Expiry
	for _, f := range in {
		out = append(out, Expiry{Kind: string(f.Kind), Subject: f.Subject, Expires: f.Expires, CheckedAt: f.CheckedAt})
	}
	return out
}
