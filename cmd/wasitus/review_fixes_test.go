package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// truncatedErrors has 40 code errors from a window that held more.
type truncatedErrors struct{ err error }

func (truncatedErrors) Name() string { return "signoz" }

func (s truncatedErrors) ErrorSamples(_ context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	if w.From.Before(blameT0) {
		return nil, nil, nil // nothing before the window
	}
	out := make([]collector.ErrorSample, 40)
	for i := range out {
		out[i] = collector.ErrorSample{ID: fmt.Sprint(i), Service: "orders-service", Message: "boom", HTTPStatus: 500,
			Time: blameT0.Add(5*time.Minute + time.Duration(i)*time.Second)}
	}
	return out, nil, s.err
}

// TestTruncatedErrorsCapConfidence: part of the errors still gives a verdict,
// but never at high confidence, and a bundle replays to the same one.
func TestTruncatedErrorsCapConfidence(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	deploy := blameChange("deploy", "orders-service", "deploy", blameT0.Add(4*time.Minute))
	run := func(src collector.ErrorSource) *verdict.Result {
		t.Helper()
		res := analyzeIncident(context.Background(), analysisSources{Errors: src, Now: win.To}, runState{},
			analysisConfig{Lookback: time.Hour}, nil, win, []event.Event{deploy})
		if res.Decision == nil || len(res.Failures) != 0 {
			t.Fatalf("decision %v, failures %v", res.Decision, res.Failures)
		}
		return res.Decision
	}

	if got := run(truncatedErrors{}); got.Side != verdict.SideOurSide || got.Confidence != verdict.ConfidenceHigh {
		t.Fatalf("all errors read: %s %s, want our side at high", got.Label(), got.Confidence)
	}
	rec := &recorder{}
	live := run(rec.wrap(analysisSources{Errors: truncatedErrors{err: fmt.Errorf("logs: %w", collector.ErrTruncated)}}).Errors)
	if live.Side != verdict.SideOurSide || live.Confidence != verdict.ConfidenceMedium {
		t.Errorf("truncated: %s %s, want our side at medium", live.Label(), live.Confidence)
	}
	if ev := strings.Join(live.Evidence, "\n"); !strings.Contains(ev, "too many errors to read them all") {
		t.Errorf("evidence does not say the errors are partial:\n%s", ev)
	}
	b := bundle.Bundle{State: bundle.State{ErrorsSource: bundle.SourceOK, ErrorsSourceName: "signoz"}, ErrorQueries: rec.errors}
	if again := run(b.ErrorSource()); summarize(*again) != summarize(*live) {
		t.Errorf("replay gives %s %s, the run gave %s %s", again.Label(), again.Confidence, live.Label(), live.Confidence)
	}
}

// TestChangesThatNeverReachedProduction are not blamed, and the evidence
// says they were left out.
func TestChangesThatNeverReachedProduction(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	staging := blameChange("staging", "orders-service", "deploy", blameT0.Add(4*time.Minute))
	staging.Attrs[correlate.AttrNotLive] = "environment staging"
	branch := blameChange("branch", "orders-service", "merge", blameT0.Add(3*time.Minute))
	branch.Attrs[correlate.AttrNotLive] = "merged into feature/x, not main"
	for _, tt := range []struct {
		events []event.Event
		want   string
	}{
		{[]event.Event{staging}, "1 change that did not reach production is not considered"},
		{[]event.Event{staging, branch}, "2 changes that did not reach production are not considered"},
	} {
		res := analyzeIncident(context.Background(), analysisSources{Errors: truncatedErrors{}, Now: win.To}, runState{},
			analysisConfig{Lookback: time.Hour}, nil, win, tt.events)
		if got := res.Decision; got.Side != verdict.SideUnknown || !strings.Contains(strings.Join(got.Evidence, "\n"), tt.want) {
			t.Errorf("%s, want UNKNOWN with %q in:\n%s", got.Label(), tt.want, strings.Join(got.Evidence, "\n"))
		}
	}
}
