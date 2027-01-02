package verdict

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
)

// TestSurgeUnchecked: when nothing compared the traffic, a change is blamed
// only for errors of a kind that was not there before it (ADR-0026).
func TestSurgeUnchecked(t *testing.T) {
	const surgeLine = "without request counts to rule out a traffic surge, no change is blamed"
	rs := labRules(t)
	change := t0.Add(-5 * time.Minute)
	deploy := []event.Event{deployEvent("dep-1", "orders-service", "Deployed v1.4.0", change)}
	log := func(msg string) fingerprint.Sample {
		return fingerprint.Sample{Time: t0, Service: "orders-service", HTTPStatus: 500, Message: msg}
	}
	at := func(s fingerprint.Sample, when time.Time) fingerprint.Sample { s.Time = when; return s }
	oldBug, newBug := log("nil pointer dereference in the report handler"), log("index out of range in the checkout handler")
	timeout, denied := log("charge: context deadline exceeded"), log("api error AccessDenied: Access Denied")
	kind := func(s fingerprint.Sample) ErrorKind { return ErrorKind{s.Service, fingerprint.Signature(s)} }
	// since is a history from an hour before t0 in which s was first seen at when.
	since := func(s fingerprint.Sample, when time.Time) *ErrorHistory {
		return &ErrorHistory{From: t0.Add(-time.Hour), First: map[ErrorKind]time.Time{kind(s): when}}
	}
	long := t0.Add(-40 * time.Minute)

	type batch struct {
		n int
		s fingerprint.Sample
	}
	for _, tt := range []struct {
		name     string
		batches  []batch
		history  *ErrorHistory
		logsOnly bool
		want     string
		evidence string // "" means the surge line must not appear
	}{
		{"traffic was compared", []batch{{20, oldBug}}, nil, false, "OUR_SIDE / change high", ""},
		{"only errors that were there before the change", []batch{{20, oldBug}}, since(oldBug, long), false, "UNKNOWN low",
			`20 of 20 errors are of a kind already logged before "Deployed v1.4.0"; ` + surgeLine},
		{"only new errors", []batch{{20, newBug}}, since(oldBug, long), false, "OUR_SIDE / change high", ""},
		{"first seen after the change, before the window", []batch{{20, oldBug}}, since(oldBug, change.Add(time.Minute)), false, "OUR_SIDE / change high", ""},
		{"first seen in the window, before the change", []batch{{20, oldBug}, {1, at(oldBug, change.Add(-time.Minute))}},
			since(newBug, change.Add(time.Minute)), false, "UNKNOWN low", "21 of 21 errors are of a kind already logged"},
		{"the same words from another service are another error", []batch{{20, oldBug}},
			&ErrorHistory{From: t0.Add(-time.Hour), First: map[ErrorKind]time.Time{{"storefront", fingerprint.Signature(oldBug)}: long}}, false, "OUR_SIDE / change high", ""},
		{"the new errors hold exactly the dominance share", []batch{{8, oldBug}, {12, newBug}}, since(oldBug, long), false, "OUR_SIDE / change high", ""},
		{"the new errors hold less than it", []batch{{9, oldBug}, {11, newBug}}, since(oldBug, long), false, "UNKNOWN low", "9 of 20 errors are of a kind already logged"},
		{"too few new errors", []batch{{1, oldBug}, {2, newBug}}, since(oldBug, long), false, "UNKNOWN low", "1 of 3 errors are of a kind already logged"},
		{"the errors before the window could not be read", []batch{{20, newBug}}, &ErrorHistory{From: t0.Add(-time.Hour), Unread: true}, false, "UNKNOWN low",
			`could not be read, so these may be older than "Deployed v1.4.0"; ` + surgeLine},
		{"just enough read before the change", []batch{{20, newBug}}, &ErrorHistory{From: change.Add(-minErrorHistory)}, false, "OUR_SIDE / change high", ""},
		{"too little read before the change", []batch{{20, newBug}}, &ErrorHistory{From: change.Add(-minErrorHistory + time.Second)}, false, "UNKNOWN low",
			"read from only 29 minutes before"},
		{"nothing read before the change", []batch{{20, newBug}}, &ErrorHistory{From: t0}, false, "UNKNOWN low", "read from only 0 minutes before"},
		// Neither rule alone would abstain: 14 of 20 are not a provider's, and
		// 14 of 20 are new. Only 8 are both.
		{"new errors that could be a provider's do not count", []batch{{6, oldBug}, {6, timeout}, {8, newBug}}, since(oldBug, long), true, "UNKNOWN low",
			"6 of 20 errors could be a provider's"},
		{"AccessDenied that was there before the change", []batch{{20, denied}}, since(denied, long), false, "UNKNOWN low",
			"20 of 20 errors are of a kind already logged"},
		{"AccessDenied that is new", []batch{{20, denied}}, since(oldBug, long), false, "OUR_SIDE / change medium", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var ss []fingerprint.Sample
			for _, b := range tt.batches {
				ss = append(ss, repeatSamples(b.n, b.s)...)
			}
			got := Decide(Input{
				Errors:         rs.Group(ss),
				Candidates:     correlate.Rank(correlate.Symptom{Start: t0, Service: "orders-service"}, deploy, correlate.DefaultWeights()),
				SurgeUnchecked: tt.history, NoClientSpans: tt.logsOnly,
			}, DefaultConfig())
			ev := strings.Join(got.Evidence, "\n")
			if describe(got) != tt.want {
				t.Errorf("got %s, want %s\n%s", describe(got), tt.want, ev)
			}
			if !strings.Contains(ev, tt.evidence) || strings.Contains(ev, surgeLine) != (tt.evidence != "") {
				t.Errorf("want the surge line: %v, and %q, in:\n%s", tt.evidence != "", tt.evidence, ev)
			}
			if got.Side == SideUnknown && len(got.Candidates) != 1 {
				t.Errorf("the change is not listed: %+v", got.Candidates)
			}
		})
	}
}

// TestInvariantUncheckedSurge: not knowing the traffic only ever takes blame
// away from a change. And a verdict of a traffic surge never turns into blaming
// a change once the traffic is gone, if the errors were there before.
func TestInvariantUncheckedSurge(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	abstained, surges := 0, 0
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		if c.noErrorSource {
			t.Skip("no error samples")
		}
		in := c.build(t, rs)
		with := Decide(in, cfg)

		h := &ErrorHistory{From: t0.Add(-2 * time.Hour), First: map[ErrorKind]time.Time{}}
		for _, g := range in.Errors.Groups {
			if r.IntN(2) == 0 {
				h.First[ErrorKind{g.Service, g.Signature}] = t0.Add(-time.Duration(r.IntN(120)) * time.Minute)
			}
		}
		blind := in
		blind.SurgeUnchecked = h
		got := Decide(blind, cfg)
		switch {
		case describe(got) == describe(with):
		case with.Side == SideOurSide && got.Side == SideUnknown:
			abstained++
		default:
			t.Errorf("%v: an unchecked surge changed %s to %s", c, describe(with), describe(got))
		}

		if with.Cause != CauseTraffic {
			return
		}
		surges++
		blind.Traffic, blind.ServiceTraffic, blind.NoTrafficSource = nil, nil, true
		for _, g := range in.Errors.Groups {
			h.First[ErrorKind{g.Service, g.Signature}] = h.From
		}
		if got := Decide(blind, cfg); got.Side == SideOurSide {
			t.Errorf("%v: %s became %s without traffic", c, describe(with), describe(got))
		}
	})
	if abstained == 0 || surges == 0 {
		t.Errorf("abstained in %d cases and saw %d surges, so the property tests little", abstained, surges)
	}
}
