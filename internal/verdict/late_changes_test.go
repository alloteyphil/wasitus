package verdict

import (
	"strings"
	"testing"

	"github.com/alloteyphil/wasitus/internal/fingerprint"
)

// A change recorded after the incident's first symptom is left out of the
// candidates. The evidence must not read "no changes" as "none at all", and
// must not claim the late change could not have caused it: in the
// OpenTelemetry Demo bench it did, and background errors had set the first
// symptom.
func TestLateChangesEvidence(t *testing.T) {
	rs := labRules(t)
	code := rs.Group(repeatSamples(12, fingerprint.Sample{
		Time: t0, Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError",
	}))
	dependency := rs.Group(repeatSamples(12, fingerprint.Sample{
		Time: t0, Service: "wallet-service", Outbound: true, HTTPStatus: 503, ServerAddress: "mockpay", Message: "HTTP 503 ServiceUnavailable",
	}))
	const late = " (first symptom at 2026-11-26 09:00 UTC); "

	tests := []struct {
		name string
		in   Input
		want string // "" with notWant: the plain line, nothing about late changes
	}{
		{
			"code errors, no change at all", Input{Errors: code},
			"no changes in the lookback window to attribute the code errors to",
		},
		{
			"code errors, one change after the first symptom", Input{Errors: code, LateChanges: 1},
			"no changes in the lookback window to attribute the code errors to" + late + "1 change after it is not considered as a cause",
		},
		{
			"code errors, two changes after the first symptom", Input{Errors: code, LateChanges: 2},
			"no changes in the lookback window to attribute the code errors to" + late + "2 changes after it are not considered as a cause",
		},
		{
			"dependency errors, no change at all", Input{Errors: dependency},
			"no changes recorded in the lookback window",
		},
		{
			"dependency errors, a change after the first symptom", Input{Errors: dependency, LateChanges: 1},
			"no changes recorded in the lookback window" + late + "1 change after it is not considered as a cause",
		},
		{
			// candidateLine: the verdict without an error source.
			"no error source, a change after the first symptom", Input{NoErrorSource: true, LateChanges: 1},
			"no changes recorded in the lookback window" + late + "1 change after it is not considered as a cause",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.in.FirstSymptom = t0
			got := Decide(tt.in, DefaultConfig())
			joined := strings.Join(got.Evidence, "\n")
			if !strings.Contains(joined, tt.want) {
				t.Errorf("evidence missing %q:\n%s", tt.want, joined)
			}
			if tt.in.LateChanges == 0 && strings.Contains(joined, "not considered as a cause") {
				t.Errorf("evidence names late changes that do not exist:\n%s", joined)
			}
			for _, claim := range []string{"cannot have caused", "only after"} {
				if strings.Contains(joined, claim) {
					t.Errorf("evidence claims %q:\n%s", claim, joined)
				}
			}
		})
	}
}

// The verdict itself does not change: a late change only changes the words.
func TestLateChangesKeepTheVerdict(t *testing.T) {
	rs := labRules(t)
	for _, in := range []Input{
		{Errors: rs.Group(repeatSamples(12, fingerprint.Sample{
			Time: t0, Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError",
		}))},
		{NoErrorSource: true},
	} {
		in.FirstSymptom = t0
		before := Decide(in, DefaultConfig())
		in.LateChanges = 3
		after := Decide(in, DefaultConfig())
		if before.Label() != after.Label() || before.Confidence != after.Confidence {
			t.Errorf("verdict changed: %s (%s) -> %s (%s)", before.Label(), before.Confidence, after.Label(), after.Confidence)
		}
	}
}
