package verdict

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

// Provider incidents are evidence on every verdict, and decide only without
// an error source (ADR-0013).
func TestProviderIncidents(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	major := ProviderIncident{Provider: "mockpay", Name: "Payments API errors", Impact: "major", Start: t0.Add(-2 * time.Minute), Hosts: []string{"mockpay"}}
	minor := major
	minor.Impact = "minor"
	other := ProviderIncident{Provider: "smsco", Name: "Delays", Impact: "major", Start: t0, Hosts: []string{"api.smsco.example"}}

	outage := repeatSamples(30, fingerprint.Sample{Time: t0, Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 503})
	panics := repeatSamples(30, fingerprint.Sample{Time: t0, Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError"})
	deploy := correlate.Rank(correlate.Symptom{Start: t0, Service: "orders-service"},
		[]event.Event{deployEvent("orders-v2", "orders-service", "Deploy orders v2", t0.Add(-3*time.Minute))},
		correlate.DefaultWeights())
	errorsUp := &traffic.Result{WindowErrorRate: 0.30, BaselineErrorRate: 0.01, WindowBuckets: 3, BaselineBuckets: 3, WindowRequests: 300, Reason: "requests 1x"}
	slightRise := &traffic.Result{WindowErrorRate: 0.04, BaselineErrorRate: 0.01, WindowBuckets: 3, BaselineBuckets: 3, WindowRequests: 300, Reason: "requests 1x"}

	tests := []struct {
		name     string
		in       Input
		label    string
		conf     Confidence
		evidence []string
		absent   []string
	}{
		{
			"dependency verdict names the matching incident",
			Input{Errors: rs.Group(outage), ProviderIncidents: []ProviderIncident{major}},
			"EXTERNAL / dependency", ConfidenceHigh,
			[]string{`mockpay's status page reported "Payments API errors" (major) from 2026-11-26 08:58 UTC, matching the failing dependency`}, nil,
		},
		{
			"an unrelated provider is listed but does not match",
			Input{Errors: rs.Group(outage), ProviderIncidents: []ProviderIncident{other}},
			"EXTERNAL / dependency", ConfidenceHigh,
			[]string{`smsco's status page reported "Delays" (major) from 2026-11-26 09:00 UTC`}, []string{"matching"},
		},
		{
			"a blamed change stays blamed, the incident is shown",
			Input{Errors: rs.Group(panics), Candidates: deploy, ProviderIncidents: []ProviderIncident{major}},
			"OUR_SIDE / change", ConfidenceHigh,
			[]string{`mockpay's status page reported "Payments API errors" (major)`}, []string{"matching"},
		},
		{
			"no error source, errors up, major incident: external at low",
			Input{NoErrorSource: true, Traffic: errorsUp, ProviderIncidents: []ProviderIncident{major}},
			"EXTERNAL / dependency", ConfidenceLow,
			[]string{"error rate 30.0% vs 1.0%", "mockpay declared a major incident while errors rose", "rests on the provider's own report", `mockpay's status page reported`},
			[]string{"matching"},
		},
		{
			"no error source, minor incident does not decide",
			Input{NoErrorSource: true, Traffic: errorsUp, ProviderIncidents: []ProviderIncident{minor}},
			"UNKNOWN", ConfidenceLow,
			[]string{"no error source is configured", `(minor)`}, nil,
		},
		{
			"no error source, errors barely rose: no decision",
			Input{NoErrorSource: true, Traffic: slightRise, ProviderIncidents: []ProviderIncident{major}},
			"UNKNOWN", ConfidenceLow,
			[]string{"no error source is configured"}, nil,
		},
		{
			"a failed status page is named but does not cap confidence",
			Input{Errors: rs.Group(outage), Missing: Missing{StatusPages: true}},
			"EXTERNAL / dependency", ConfidenceHigh,
			[]string{"a status page could not be read"}, nil,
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
			for _, w := range tt.absent {
				if strings.Contains(joined, w) {
					t.Errorf("evidence should not contain %q:\n%s", w, joined)
				}
			}
		})
	}
}
