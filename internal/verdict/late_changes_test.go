package verdict

import (
	"strings"
	"testing"

	"github.com/alloteyphil/wasitus/internal/fingerprint"
)

// A change recorded after the incident began is left out of the
// candidates, so the evidence must not say no change was recorded (found by
// the OpenTelemetry Demo bench: the flag flip came after constant background
// errors had "started" the incident).
func TestLateChangesEvidence(t *testing.T) {
	rs := labRules(t)
	code := rs.Group(repeatSamples(12, fingerprint.Sample{
		Time: t0, Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError",
	}))
	dependency := rs.Group(repeatSamples(12, fingerprint.Sample{
		Time: t0, Service: "wallet-service", Outbound: true, HTTPStatus: 503, ServerAddress: "mockpay", Message: "HTTP 503 ServiceUnavailable",
	}))

	tests := []struct {
		name    string
		errors  fingerprint.Report
		late    int
		want    string
		notWant string
	}{
		{
			"code errors, no change at all", code, 0,
			"no changes in the lookback window to attribute the code errors to", "only after",
		},
		{
			"code errors, one change after the start", code, 1,
			"1 change was recorded, but only after the incident's first symptom at 2026-11-26 09:00 UTC, so it cannot have caused it",
			"no changes in the lookback window",
		},
		{
			"code errors, two changes after the start", code, 2,
			"2 changes were recorded, but only after the incident's first symptom at 2026-11-26 09:00 UTC, so they cannot have caused it",
			"no changes in the lookback window",
		},
		{
			"dependency errors, no change at all", dependency, 0,
			"no changes recorded in the lookback window", "only after",
		},
		{
			"dependency errors, a change after the start", dependency, 1,
			"1 change was recorded, but only after", "no changes recorded",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(Input{Errors: tt.errors, LateChanges: tt.late, IncidentStart: t0}, DefaultConfig())
			joined := strings.Join(got.Evidence, "\n")
			if !strings.Contains(joined, tt.want) {
				t.Errorf("evidence missing %q:\n%s", tt.want, joined)
			}
			if strings.Contains(joined, tt.notWant) {
				t.Errorf("evidence has %q:\n%s", tt.notWant, joined)
			}
		})
	}
}

// The verdict itself does not change: a late change only changes the words.
func TestLateChangesKeepTheVerdict(t *testing.T) {
	rs := labRules(t)
	in := Input{Errors: rs.Group(repeatSamples(12, fingerprint.Sample{
		Time: t0, Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError",
	}))}
	before := Decide(in, DefaultConfig())
	in.LateChanges, in.IncidentStart = 3, t0
	after := Decide(in, DefaultConfig())
	if before.Label() != after.Label() || before.Confidence != after.Confidence {
		t.Errorf("verdict changed: %s (%s) -> %s (%s)", before.Label(), before.Confidence, after.Label(), after.Confidence)
	}
}
