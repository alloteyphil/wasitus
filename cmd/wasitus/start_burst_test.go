package main

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// Tests for ADR-0018: an error group starts at its first burst (5 errors
// within 5 minutes), and the start is never earlier than with each group
// starting at its first error.

func TestBurstStart(t *testing.T) {
	ts := func(offsets ...time.Duration) []time.Time {
		var out []time.Time
		for _, o := range offsets {
			out = append(out, at("10:00:00").Add(o))
		}
		return out
	}
	m := time.Minute
	tests := []struct {
		name  string
		times []time.Time
		want  time.Time
		ok    bool
	}{
		{"none", nil, time.Time{}, false},
		{"four only", ts(0, m, 2*m, 3*m), time.Time{}, false},
		{"five in under 5 minutes", ts(0, m, 2*m, 3*m, 4*m), at("10:00:00"), true},
		{"five spanning exactly 5 minutes", ts(0, m, 2*m, 3*m, 5*m), time.Time{}, false},
		{"stray error, then a burst", ts(0, 10*m, 10*m+10*time.Second, 10*m+20*time.Second, 10*m+30*time.Second, 10*m+40*time.Second), at("10:10:00"), true},
		{"one every 10 minutes", ts(0, 10*m, 20*m, 30*m, 40*m, 50*m, 60*m), time.Time{}, false},
		{"same instant", ts(0, 0, 0, 0, 0), at("10:00:00"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := burstStart(tt.times)
			if ok != tt.ok || !got.Equal(tt.want) {
				t.Fatalf("burstStart = %v, %v; want %v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

// The bench's flagd timeout: one error every 10 minutes from the service, in
// a 60-minute window, and the flag at 10:40 starts a burst of real errors in
// the same service. The background has 6 errors in the window, so a
// per-group minimum of 5 would let it start the incident at 10:00; it has no
// burst, so the start is the fault's, and the flag is a candidate, capped
// at medium as the start moved later.
func TestBurstBackgroundInALongWindow(t *testing.T) {
	win := event.Window{From: at("10:00:00"), To: at("11:00:00")}
	background := every("payment", "deadline exceeded after 600s", at("09:01:00"), win.To, 10*time.Minute)
	fault := every("payment", "charge failed: invalid token", at("10:40:10"), at("10:50:00"), 20*time.Second)
	flip := blameChange("flag-on", "payment", "deploy", at("10:40:00"))
	events := []event.Event{flip}

	var window, lookback []fingerprint.Sample
	for _, s := range concat(background, fault) {
		if s.Time.Before(win.From) {
			lookback = append(lookback, s)
		} else {
			window = append(window, s)
		}
	}
	rep := startRules(t).Group(window)
	sm := newStartModel(events, rep, window, &baselineSamples{From: at("09:00:00"), Samples: lookback}, win)
	if want := at("10:40:10"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v (the fault's burst)", sm.Start, want)
	}
	if sm.NoBurst != 1 {
		t.Errorf("NoBurst = %d, want 1 (the background)", sm.NoBurst)
	}
	cands := rankChanges(events, sm, time.Hour)
	if len(cands) == 0 || cands[0].Change.ID != "flag-on" {
		t.Fatalf("candidates = %+v, want flag-on", cands)
	}
	info := startEvidence(events, sm)
	if !info.Moved || len(info.MovedChanges) != 1 || info.NoBurstGroups != 1 {
		t.Fatalf("startEvidence = %+v, want moved with flag-on and 1 group without a burst", info)
	}
	v := verdict.Decide(verdict.Input{Errors: rep, Candidates: cands, FirstSymptom: sm.Start, Start: info}, verdict.DefaultConfig())
	if v.Side != verdict.SideOurSide || v.Confidence == verdict.ConfidenceHigh {
		t.Fatalf("verdict %s %s, want OUR_SIDE capped at medium", v.Label(), v.Confidence)
	}
	if joined := strings.Join(v.Evidence, "\n"); !strings.Contains(joined, "1 error group(s) had no burst (5 errors in 5 minutes)") {
		t.Errorf("evidence lacks the ADR-0018 line:\n%s", joined)
	}
}

// A stray error before a real fault, in the same group: the group starts at
// its burst, so the change between the two is a candidate.
func TestBurstStrayErrorBeforeTheFault(t *testing.T) {
	stray := every("checkout", "payment unreachable: connection refused", at("10:02:00"), at("10:02:01"), time.Second)
	fault := every("checkout", "payment unreachable: connection refused", at("10:10:10"), at("10:20:00"), 20*time.Second)
	events := []event.Event{blameChange("flag-on", "checkout", "deploy", at("10:10:00"))}
	sm, _ := model(t, concat(stray, fault), events)
	if want := at("10:10:10"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v", sm.Start, want)
	}
	if cands := rankChanges(events, sm, time.Hour); len(cands) == 0 || cands[0].Change.ID != "flag-on" {
		t.Fatalf("candidates = %+v, want flag-on", cands)
	}
}

// A burst before a change: the incident had begun, so the change (a
// responder's rollback, say) stays dropped.
func TestBurstBeforeAChangeKeepsItDropped(t *testing.T) {
	errs := every("checkout", "panic: nil map", at("10:03:00"), at("10:20:00"), 20*time.Second)
	events := []event.Event{blameChange("rollback", "checkout", "rollback", at("10:06:00"))}
	sm, _ := model(t, errs, events)
	if want := at("10:03:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v", sm.Start, want)
	}
	for _, c := range rankChanges(events, sm, time.Hour) {
		if c.Change.ID == "rollback" {
			t.Fatal("the rollback is a candidate")
		}
	}
}

// Decision 4: the cases where burst starts alone would move the start
// earlier than each group starting at its first error. In each the start
// and targets are the first-error model's.
func TestBurstNeverEarlier(t *testing.T) {
	tests := []struct {
		name   string
		errs   []fingerprint.Sample
		events []event.Event
		want   time.Time
	}{
		{
			// Rule 0 loses every target and would fall back to the start
			// before ADR-0016, the resolved alert at 10:01.
			name:   "no group has a burst",
			errs:   concat(every("checkout", "timeout", at("10:04:00"), at("10:30:00"), 8*time.Minute)),
			events: []event.Event{alert("checkout", "resolved", at("10:01:00"))},
			want:   at("10:04:00"),
		},
		{
			// An ongoing dense group sets rule 0's start at the window's
			// start; the fresh sparse group, rule 3's target, has no burst.
			name: "ongoing dense group and fresh sparse group",
			errs: concat(
				every("cart", "redis timeout", stFrom, stWin.To, 30*time.Second),
				every("cart", "checkout total mismatch", at("10:05:00"), at("10:30:00"), 4*time.Minute),
			),
			want: at("10:05:00"),
		},
		{
			// A fired unattributed alert is dropped beside a service's
			// target, but would be rule 0's only target if the service's
			// group, which has no burst, were left out.
			name:   "unattributed alert and a group without a burst",
			errs:   every("checkout", "timeout", at("10:05:00"), at("10:20:00"), 6*time.Minute),
			events: []event.Event{alert("", "firing", at("10:02:00"))},
			want:   at("10:05:00"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sm, _ := model(t, tt.errs, tt.events)
			if !sm.Start.Equal(tt.want) {
				t.Fatalf("Start = %v, want %v", sm.Start, tt.want)
			}
			if sm.NoBurst != 0 {
				t.Errorf("NoBurst = %d, want 0: the first-error model was used", sm.NoBurst)
			}
		})
	}
}

// On equal starts the first-error model is used with its targets: a group
// without a burst keeps its own target, so a change ranked against that
// service keeps its score.
func TestBurstTieUsesTheFirstErrorTargets(t *testing.T) {
	events := []event.Event{alert("payment", "firing", at("10:05:00"))}
	sparse := every("checkout", "timeout", at("10:08:00"), at("10:30:00"), 6*time.Minute)
	sm, _ := model(t, sparse, events)
	if want := at("10:05:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v", sm.Start, want)
	}
	want := []correlate.Symptom{{Start: at("10:08:00"), Service: "checkout"}, {Start: at("10:05:00"), Service: "payment"}}
	if len(sm.Targets) != len(want) {
		t.Fatalf("Targets = %+v, want %+v", sm.Targets, want)
	}
	for i := range want {
		if sm.Targets[i].Service != want[i].Service || !sm.Targets[i].Start.Equal(want[i].Start) {
			t.Fatalf("Targets = %+v, want %+v", sm.Targets, want)
		}
	}
}

// One signature in two classes is two groups: their errors are not pooled
// into one burst. Here 3 + 2 errors within a minute, and a third group's
// burst at 10:10. Pooled, the pair would burst at 10:02, the same start as
// first errors give, and the first-error model would be used.
func TestBurstDoesNotPoolGroupsAcrossClasses(t *testing.T) {
	times := func(from string, n int) []time.Time {
		var out []time.Time
		for i := range n {
			out = append(out, at(from).Add(time.Duration(i)*10*time.Second))
		}
		return out
	}
	group := func(class fingerprint.Class, svc, sig string, ts []time.Time) fingerprint.Group {
		return fingerprint.Group{Class: class, Service: svc, Signature: sig, Count: len(ts), First: ts[0], Last: ts[len(ts)-1], Times: ts}
	}
	rep := fingerprint.Report{Groups: []fingerprint.Group{
		group(fingerprint.ClassCode, "checkout", "HTTP 503", times("10:02:00", 3)),
		group(fingerprint.ClassDependency, "checkout", "HTTP 503", times("10:02:30", 2)),
		group(fingerprint.ClassCode, "checkout", "panic: nil map", times("10:10:00", 20)),
	}}
	for _, g := range rep.Groups {
		rep.Total += g.Count
	}
	sm := newStartModel(nil, rep, nil, nil, stWin)
	if want := at("10:10:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v (the 503s are two groups, neither with a burst)", sm.Start, want)
	}
	if sm.NoBurst != 2 {
		t.Errorf("NoBurst = %d, want 2", sm.NoBurst)
	}
}

// The evidence counts only groups with no burst at or before the start used
// (review of #86). An ongoing load-generator group keeps rule 0's share
// total large, so checkout's small group passes the share only in rule 3.
// payment has a stray error at 10:01 and bursts at 10:12; checkout has one
// at 10:00:30 and bursts at 10:08, which sets the start. Only payment had
// no burst at or before it.
func TestBurstNoBurstCountsOnlyGroupsWithoutABurst(t *testing.T) {
	noise := every("load-generator", "agent unreachable", stFrom, stWin.To, 20*time.Second)
	payment := concat(
		every("payment", "charge failed", at("10:01:00"), at("10:01:01"), time.Second),
		every("payment", "charge failed", at("10:12:00"), at("10:17:00"), 10*time.Second),
	)
	checkout := concat(
		every("checkout", "cart total mismatch", at("10:00:30"), at("10:00:31"), time.Second),
		every("checkout", "cart total mismatch", at("10:08:00"), at("10:09:00"), 10*time.Second),
	)
	sm, _ := model(t, concat(noise, payment, checkout), nil)
	if !sm.Burst {
		t.Fatalf("Burst = false (start %v), want the burst model", sm.Start)
	}
	if want := at("10:08:00"); !sm.Start.Equal(want) {
		t.Fatalf("Start = %v, want %v (checkout's burst)", sm.Start, want)
	}
	if sm.NoBurst != 1 {
		t.Fatalf("NoBurst = %d, want 1 (payment; checkout set the start with its burst)", sm.NoBurst)
	}
}
