package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/config"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// fakeSource is an error and traffic source with a name other than SigNoz, to
// check the analysis does not assume a backend (ADR-0012).
type fakeSource struct {
	name       string
	errSamples []collector.ErrorSample
	errErr     error
	trafficErr error
}

func (f fakeSource) Name() string { return f.name }

func (f fakeSource) ErrorSamples(context.Context, event.Window) ([]collector.ErrorSample, []string, error) {
	return f.errSamples, []string{"error note"}, f.errErr
}

func (f fakeSource) TrafficBuckets(context.Context, event.Window, time.Duration) (map[string][]collector.TrafficBucket, []string, error) {
	return nil, []string{"traffic note"}, f.trafficErr
}

func TestAnalyzeWithoutSources(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(15 * time.Minute)}
	out := analyzeIncident(context.Background(), analysisSources{}, &config.Config{}, nil, win, nil, verdict.Missing{})
	if len(out.Failures) != 0 || len(out.Warnings) != 0 {
		t.Errorf("failures %v, warnings %v; want none", out.Failures, out.Warnings)
	}
	if out.Verdict == nil {
		t.Fatal("no verdict")
	}
}

func TestAnalyzeNamesItsSources(t *testing.T) {
	src := fakeSource{
		name:       "promlike",
		errSamples: []collector.ErrorSample{{Time: blameT0, Service: "orders-service", HTTPStatus: 500, Message: "boom"}},
		trafficErr: errors.New("query timed out"),
	}
	win := event.Window{From: blameT0, To: blameT0.Add(15 * time.Minute)}
	out := analyzeIncident(context.Background(), analysisSources{Errors: src, Traffic: src}, &config.Config{}, nil, win, nil, verdict.Missing{})

	warnings := strings.Join(out.Warnings, "\n")
	for _, want := range []string{"promlike: error note", "promlike: traffic note"} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings %q do not contain %q", warnings, want)
		}
	}
	if len(out.Failures) != 1 || !strings.Contains(out.Failures[0].Error(), "promlike: window traffic: query timed out") {
		t.Errorf("failures = %v, want one naming promlike's window traffic", out.Failures)
	}
	if len(out.ErrorGroups) != 1 {
		t.Errorf("error groups = %d, want 1 from the fake source", len(out.ErrorGroups))
	}
}
