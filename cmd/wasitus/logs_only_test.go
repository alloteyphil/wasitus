package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

// logsOnlyBundle is a scenario's bundle as a source with only logs would have
// recorded it: every span is gone (ADR-0024).
func logsOnlyBundle(t *testing.T, id string) *bundle.Bundle {
	t.Helper()
	b, err := readBundle(filepath.Join(bundleFixtures, "synthetic-"+id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range b.ErrorQueries {
		q := &b.ErrorQueries[i]
		q.Samples = slices.DeleteFunc(q.Samples, func(s collector.ErrorSample) bool { return s.Signal != "logs" })
	}
	b.State.NoClientSpans = true
	return b
}

// harmlessDeploy is S7's deploy, which changed only log wording.
func harmlessDeploy(t *testing.T) event.Event {
	t.Helper()
	b := logsOnlyBundle(t, "S7")
	i := slices.IndexFunc(b.Events, func(e event.Event) bool { return e.Kind == event.KindChange })
	if i < 0 {
		t.Fatal("S7 has no change")
	}
	return b.Events[i]
}

// TestLogsOnlyScenarios replays S1 to S8 from their logs alone. No verdict may
// be on the wrong side or stronger than the one spans give.
func TestLogsOnlyScenarios(t *testing.T) {
	for _, tt := range []struct {
		name, id string
		deploy   bool
		message  string // when set, replaces every error message
		want     string
		evidence string
	}{
		{name: "S1", id: "S1", want: "OUR_SIDE / change medium", evidence: "read from logs only"},
		{name: "S2", id: "S2", want: "UNKNOWN low", evidence: "40 of 40 errors could be a provider's"},
		// The case that must never be OUR_SIDE: a provider's outage minutes
		// after a deploy that had nothing to do with it.
		{name: "S2 after a deploy", id: "S2", deploy: true, want: "UNKNOWN low", evidence: "40 of 40 errors could be a provider's"},
		{name: "S2 timing out after a deploy", id: "S2", deploy: true, message: "charge: context deadline exceeded",
			want: "UNKNOWN low", evidence: "40 of 40 errors could be a provider's"},
		{name: "S3", id: "S3", want: "EXTERNAL / account medium", evidence: "read from logs only"},
		{name: "S4", id: "S4", want: "EXTERNAL / limit medium"},
		{name: "S5", id: "S5", want: "EXTERNAL / expiry medium"},
		{name: "S6", id: "S6", want: "EXTERNAL / traffic high"},
		{name: "S7", id: "S7", want: "EXTERNAL / account medium", evidence: "not blamed"},
		{name: "S8", id: "S8", want: "UNKNOWN low"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := logsOnlyBundle(t, tt.id)
			if tt.deploy {
				b.Events = append(b.Events, harmlessDeploy(t))
				event.Sort(b.Events)
			}
			if tt.message != "" {
				for i := range b.ErrorQueries {
					for j := range b.ErrorQueries[i].Samples {
						b.ErrorQueries[i].Samples[j].Message = tt.message
					}
				}
			}
			// Through the file format, so the field survives a bundle.
			data, err := bundle.Encode(b)
			if err != nil {
				t.Fatal(err)
			}
			if b, err = bundle.Decode(data); err != nil {
				t.Fatal(err)
			}
			res, err := replayBundle(b)
			if err != nil {
				t.Fatal(err)
			}
			got := res.Decision
			if s := got.Label() + " " + string(got.Confidence); s != tt.want {
				t.Errorf("got %s, want %s\n%s", s, tt.want, strings.Join(got.Evidence, "\n"))
			}
			if !strings.Contains(strings.Join(got.Evidence, "\n"), tt.evidence) {
				t.Errorf("evidence lacks %q:\n%s", tt.evidence, strings.Join(got.Evidence, "\n"))
			}
		})
	}
}

// TestBundleRecordsNoClientSpans: a run's bundle keeps the fact, so its replay
// applies the same limits.
func TestBundleRecordsNoClientSpans(t *testing.T) {
	src := logsOnlyBundle(t, "S3")
	for _, logsOnly := range []bool{true, false} {
		b := newBundle(bundleRun{
			win: event.Window{From: src.From, To: src.To}, now: src.Now, analysisRan: true,
			src: analysisSources{Errors: src.ErrorSource()}, st: runState{NoClientSpans: logsOnly},
		})
		if b.State.NoClientSpans != logsOnly {
			t.Errorf("NoClientSpans = %v, want %v", b.State.NoClientSpans, logsOnly)
		}
	}
}
