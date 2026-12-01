package verdict

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

// With no error source (Prometheus only, ADR-0012) a surge can still be
// called; everything else is UNKNOWN with the reason, never "could not read".
func TestNoErrorSource(t *testing.T) {
	cfg := DefaultConfig()
	surge := &traffic.Result{IsSpike: true, Factor: 10, WindowRequests: 12000, ExpectedRequests: 1200,
		WindowErrorRate: 0.004, BaselineErrorRate: 0.003, WindowBuckets: 12, BaselineBuckets: 12,
		Reason: "requests 10x the 7-day median for this time of day (12000 vs 1200 expected)"}
	storm := *surge
	storm.WindowErrorRate = 0.16 // retry storm: errors up with traffic
	deploy := correlate.Rank(correlate.Symptom{Start: t0, Service: "orders-service"},
		[]event.Event{deployEvent("orders-v2", "orders-service", "Deploy orders v2", t0.Add(-3*time.Minute))},
		correlate.DefaultWeights())

	tests := []struct {
		name     string
		in       Input
		label    string
		conf     Confidence
		evidence []string
	}{
		{
			"surge with a steady error rate", Input{NoErrorSource: true, Traffic: surge},
			"EXTERNAL / traffic", ConfidenceMedium,
			[]string{"10x", "error rate 0.4% vs 0.3%", "mix of errors could not be checked"},
		},
		{
			// High factor would give high with an error source; not here.
			"surge with a deploy is not blamed", Input{NoErrorSource: true, Traffic: surge, Candidates: deploy},
			"EXTERNAL / traffic", ConfidenceMedium,
			[]string{`"Deploy orders v2"`, "was not blamed because traffic surged with a steady error rate"},
		},
		{
			"retry storm is unknown", Input{NoErrorSource: true, Traffic: &storm, Candidates: deploy},
			"UNKNOWN", ConfidenceLow,
			[]string{"no error source is configured", "add sources.signoz", "error rate 16.0% vs 0.3%", "top change candidate: Deploy orders v2"},
		},
		{
			"no traffic either", Input{NoErrorSource: true},
			"UNKNOWN", ConfidenceLow,
			[]string{"no error source is configured", "no changes recorded"},
		},
		{
			"a missing change source is still named", Input{NoErrorSource: true, Traffic: surge, Missing: Missing{Changes: true}},
			"EXTERNAL / traffic", ConfidenceMedium,
			[]string{"a change source could not be read"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(tt.in, cfg)
			if got.Label() != tt.label || got.Confidence != tt.conf {
				t.Errorf("got %s (%s), want %s (%s)\nevidence: %v", got.Label(), got.Confidence, tt.label, tt.conf, got.Evidence)
			}
			joined := strings.Join(got.Evidence, "\n")
			for _, w := range tt.evidence {
				if !strings.Contains(joined, w) {
					t.Errorf("evidence missing %q:\n%s", w, joined)
				}
			}
			if strings.Contains(joined, "could not be read completely") {
				t.Errorf("no error source is not a failed source:\n%s", joined)
			}
		})
	}
}
