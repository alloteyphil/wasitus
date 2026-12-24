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

// hostlessDependencyLogs are how a provider's outage reads in a log that does
// not say who was called.
var hostlessDependencyLogs = []string{
	"request failed: mockpay rejected the charge: HTTP 503 ServiceUnavailable: Try again later.",
	"request failed: charge: context deadline exceeded",
	"request failed: dial tcp: connection refused",
}

// TestInvariantLosingClientSpansNeverStrengthens: reading the same errors
// from logs, without the spans that show who was called (ADR-0024), never
// raises a verdict's strength and never moves it to the other side.
func TestInvariantLosingClientSpansNeverStrengthens(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	decided := 0
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		if c.noErrorSource {
			t.Skip("no error samples to lose spans from")
		}
		logs := c.clone()
		logs.logsOnly = true
		logs.dependencyLog = hostlessDependencyLogs[r.IntN(len(hostlessDependencyLogs))]
		a, b := Decide(c.build(t, rs), cfg), Decide(logs.build(t, rs), cfg)
		if strength(b) > strength(a) {
			t.Errorf("%v: logs only (%q) raised %s to %s", c, logs.dependencyLog, describe(a), describe(b))
		}
		if b.Side != SideUnknown && a.Side != SideUnknown && a.Side != b.Side {
			t.Errorf("%v: logs only (%q) moved %s to %s", c, logs.dependencyLog, describe(a), describe(b))
		}
		if b.Side != SideUnknown {
			decided++
		}
	})
	if decided < invariantCases/10 {
		t.Errorf("only %d logs-only cases were decided, so the property tests little", decided)
	}
}

func TestLogsOnly(t *testing.T) {
	const (
		providerLine = "could be a provider's"
		capLine      = "read from logs only"
	)
	panicLog := templates[kindCode]
	log := func(msg string) fingerprint.Sample {
		return fingerprint.Sample{Service: "orders-service", HTTPStatus: 502, Message: msg}
	}
	deploy := []event.Event{deployEvent("dep-1", "orders-service", "Deployed v1.4.0", t0.Add(-5*time.Minute))}

	type batch struct {
		n int
		s fingerprint.Sample
	}
	for _, tt := range []struct {
		name     string
		batches  []batch
		changes  []event.Event
		spans    bool // the source has client spans
		want     string
		evidence []string
		not      []string
	}{
		{
			name:    "our panic after our deploy is blamed, at medium",
			batches: []batch{{20, panicLog}}, changes: deploy,
			want: "OUR_SIDE / change medium", evidence: []string{capLine}, not: []string{providerLine},
		},
		{
			name:    "the same with client spans stays high",
			batches: []batch{{20, panicLog}}, changes: deploy, spans: true,
			want: "OUR_SIDE / change high", not: []string{capLine, providerLine},
		},
		{
			name:    "uncorroborated provider words are not blamed on a deploy",
			batches: []batch{{20, log(hostlessDependencyLogs[0])}}, changes: deploy,
			want: "UNKNOWN low", evidence: []string{"20 of 20 errors " + providerLine}, not: []string{"below the"},
		},
		{
			name:    "a timeout with no host is not blamed on a deploy",
			batches: []batch{{20, log(hostlessDependencyLogs[1])}}, changes: deploy,
			want: "UNKNOWN low", evidence: []string{"20 of 20 errors " + providerLine},
		},
		{
			name:    "without a change the evidence still says why",
			batches: []batch{{20, log(hostlessDependencyLogs[2])}},
			want:    "UNKNOWN low", evidence: []string{providerLine, "no changes in the lookback window"},
		},
		{
			name:    "a few unclear errors do not hide our own",
			batches: []batch{{16, panicLog}, {4, log(hostlessDependencyLogs[1])}}, changes: deploy,
			want: "OUR_SIDE / change medium", not: []string{providerLine},
		},
		{
			name:    "exactly the dominance share of clear errors is enough",
			batches: []batch{{12, panicLog}, {8, log(hostlessDependencyLogs[1])}}, changes: deploy,
			want: "OUR_SIDE / change medium",
		},
		{
			name:    "below the dominance share is not",
			batches: []batch{{11, panicLog}, {9, log(hostlessDependencyLogs[1])}}, changes: deploy,
			want: "UNKNOWN low", evidence: []string{"9 of 20 errors " + providerLine},
		},
		{
			name:    "a timeout calling our own host is ours",
			batches: []batch{{20, log(`Post "http://wallet-service:8080/charge": context deadline exceeded`)}},
			changes: deploy,
			want:    "OUR_SIDE / change medium", not: []string{providerLine},
		},
		{
			name:    "a suspended account is external, at medium",
			batches: []batch{{20, log("mockpay rejected the charge: HTTP 402 AccountSuspended")}}, changes: deploy,
			want: "EXTERNAL / account medium", evidence: []string{capLine},
		},
		{
			// Known limit (ADR-0024): a bare status says nothing about whose
			// it is, so it still counts as ours; the cap keeps it at medium.
			name:    "a bare 503 is still read as ours",
			batches: []batch{{20, log("request failed: HTTP 503")}}, changes: deploy,
			want: "OUR_SIDE / change medium", evidence: []string{capLine},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var samples []fingerprint.Sample
			for _, b := range tt.batches {
				b.s.Time = t0
				samples = append(samples, repeatSamples(b.n, b.s)...)
			}
			got := Decide(Input{
				Errors:        labRules(t).Group(samples),
				Candidates:    correlate.Rank(correlate.Symptom{Start: t0, Service: "orders-service"}, tt.changes, correlate.DefaultWeights()),
				NoClientSpans: !tt.spans,
			}, DefaultConfig())
			if describe(got) != tt.want {
				t.Errorf("got %s, want %s\n%s", describe(got), tt.want, strings.Join(got.Evidence, "\n"))
			}
			ev := strings.Join(got.Evidence, "\n")
			for _, s := range tt.evidence {
				if !strings.Contains(ev, s) {
					t.Errorf("evidence lacks %q:\n%s", s, ev)
				}
			}
			for _, s := range tt.not {
				if strings.Contains(ev, s) {
					t.Errorf("evidence has %q:\n%s", s, ev)
				}
			}
		})
	}
}

// TestLogsOnlyMixedErrors pins a mix the generator rarely draws: when most
// errors are ours and the rest a provider's, losing the spans turns the rest
// into code too. The purer share must not lift the verdict above medium.
func TestLogsOnlyMixedErrors(t *testing.T) {
	rs := labRules(t)
	for ours := 24; ours <= 40; ours += 2 {
		c := genCase{
			counts:  map[kind]int{kindCode: ours, kindDependency: 40 - ours},
			changes: []event.Event{deployEvent("dep-1", "orders-service", "Deployed v1.4.0", t0.Add(-5*time.Minute))},
		}
		logs := c.clone()
		logs.logsOnly, logs.dependencyLog = true, hostlessDependencyLogs[1]
		a, b := Decide(c.build(t, rs), DefaultConfig()), Decide(logs.build(t, rs), DefaultConfig())
		if strength(b) > strength(a) || describe(b) != "OUR_SIDE / change medium" {
			t.Errorf("%d of 40 errors ours: %s with spans, %s from logs, want OUR_SIDE / change medium", ours, describe(a), describe(b))
		}
	}
}
