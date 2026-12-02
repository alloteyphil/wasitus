package main

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// The OpenTelemetry Demo bench's payment-failure run: errors from the
// window's start, then a flag flip. The flip is left out of the candidates
// (it came after the first symptom), and the verdict says it was recorded
// too late rather than "no changes recorded".
func TestLateChangesFromTheTimeline(t *testing.T) {
	rs, err := fingerprint.LoadRules(nil, fingerprint.Options{InternalHosts: []string{"orders-service"}})
	if err != nil {
		t.Fatal(err)
	}
	rep := rs.Group(blameSamples(20, "orders-service", "boom", blameT0))
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	events := []event.Event{
		blameChange("before-the-lookback", "orders-service", "deploy", blameT0.Add(-2*time.Hour)),
		blameChange("flag-on", "orders-service", "deploy", blameT0.Add(15*time.Minute)),
		blameChange("flag-off", "orders-service", "deploy", blameT0.Add(25*time.Minute)),
		{ID: "alert", Time: blameT0.Add(20 * time.Minute), Kind: event.KindSymptom, Service: "orders-service"},
	}

	late, start := lateChanges(events, rep, win)
	if late != 2 || !start.Equal(blameT0) {
		t.Fatalf("lateChanges = %d, %s; want 2, %s", late, start, blameT0)
	}
	if c := rankChanges(events, rep, win, time.Hour); len(c) != 0 {
		t.Fatalf("rankChanges = %d candidates, want none", len(c))
	}

	v := verdict.Decide(verdict.Input{
		Errors:        rep,
		Candidates:    rankChanges(events, rep, win, time.Hour),
		LateChanges:   late,
		IncidentStart: start,
	}, verdict.DefaultConfig())
	joined := strings.Join(v.Evidence, "\n")
	if !strings.Contains(joined, "2 changes were recorded, but only after the incident's first symptom at 2026-11-26 09:00 UTC") {
		t.Errorf("evidence does not explain the late changes:\n%s", joined)
	}
	if strings.Contains(joined, "no changes") {
		t.Errorf("evidence still says no changes:\n%s", joined)
	}
}

func TestLateChangesNone(t *testing.T) {
	rep := fingerprint.Report{}
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	events := []event.Event{blameChange("earlier", "orders-service", "deploy", blameT0.Add(-10*time.Minute))}
	if late, _ := lateChanges(events, rep, win); late != 0 {
		t.Errorf("lateChanges = %d, want 0 (the change came before the window)", late)
	}
}
