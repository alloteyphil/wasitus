package main

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// lateDecide builds the verdict the way analyzeIncident does for the
// change-related inputs.
func lateDecide(t *testing.T, ss []fingerprint.Sample, events []event.Event, win event.Window) (verdict.Result, int) {
	t.Helper()
	rs, err := fingerprint.LoadRules(nil, fingerprint.Options{InternalHosts: []string{"orders-service"}})
	if err != nil {
		t.Fatal(err)
	}
	rep := rs.Group(ss)
	in := verdict.Input{
		Errors:       rep,
		Candidates:   rankChanges(events, startOf(events, rep, win), time.Hour),
		LateChanges:  lateChanges(events, startOf(events, rep, win)),
		FirstSymptom: startOf(events, rep, win).Start,
	}
	if len(in.Candidates) != 0 {
		t.Fatalf("rankChanges = %d candidates, want none", len(in.Candidates))
	}
	return verdict.Decide(in, verdict.DefaultConfig()), in.LateChanges
}

func wantEvidence(t *testing.T, v verdict.Result, want string) {
	t.Helper()
	joined := strings.Join(v.Evidence, "\n")
	if !strings.Contains(joined, want) {
		t.Errorf("evidence missing %q:\n%s", want, joined)
	}
	for _, claim := range []string{"cannot have caused", "only after"} {
		if strings.Contains(joined, claim) {
			t.Errorf("evidence claims %q:\n%s", claim, joined)
		}
	}
}

// The OpenTelemetry Demo bench's payment-failure run: errors from the
// window's start, then a flag flip on and off. Both flips come after the
// first symptom, so neither is a candidate, and the evidence says so.
func TestLateChangesFlagAfterBackgroundErrors(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	v, late := lateDecide(t, blameSamples(20, "orders-service", "boom", blameT0), []event.Event{
		blameChange("flag-on", "orders-service", "deploy", blameT0.Add(15*time.Minute)),
		blameChange("flag-off", "orders-service", "deploy", blameT0.Add(25*time.Minute)),
		// The same change reported twice counts once, as rankChanges keys it.
		blameChange("flag-off", "orders-service", "deploy", blameT0.Add(25*time.Minute)),
		{ID: "alert", Time: blameT0.Add(20 * time.Minute), Kind: event.KindSymptom, Service: "orders-service"},
	}, win)
	if late != 2 {
		t.Errorf("lateChanges = %d, want 2", late)
	}
	wantEvidence(t, v, "no changes in the lookback window to attribute the code errors to"+
		" (first symptom at 2026-11-26 09:00 UTC); 2 changes after it are not considered as a cause")
}

// A change collected (inside the timeline's lookback) but more than the
// ranking lookback before the first symptom, then a rollback after it. The
// evidence must not say changes came "only after" the first symptom.
func TestLateChangesWithAnOldChangeBefore(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	first := blameT0.Add(20 * time.Minute) // 09:20
	v, late := lateDecide(t, blameSamples(20, "orders-service", "boom", first), []event.Event{
		blameChange("deploy", "orders-service", "deploy", blameT0.Add(-50*time.Minute)),    // 08:10, 70 min before
		blameChange("rollback", "orders-service", "rollback", blameT0.Add(25*time.Minute)), // 09:25
	}, win)
	if late != 1 {
		t.Errorf("lateChanges = %d, want 1 (the rollback)", late)
	}
	wantEvidence(t, v, "no changes in the lookback window to attribute the code errors to"+
		" (first symptom at 2026-11-26 09:20 UTC); 1 change after it is not considered as a cause")
}

func TestLateChangesNone(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	events := []event.Event{blameChange("earlier", "orders-service", "deploy", blameT0.Add(-10*time.Minute))}
	if late := lateChanges(events, startOf(events, fingerprint.Report{}, win)); late != 0 {
		t.Errorf("lateChanges = %d, want 0 (the change came before the window)", late)
	}
}

// startOf is the incident start as analyzeIncident sets it when the
// lookback's error samples were not fetched: ADR-0016 rule 0 only.
func startOf(events []event.Event, rep fingerprint.Report, win event.Window) startModel {
	return newStartModel(events, rep, nil, nil, win)
}
