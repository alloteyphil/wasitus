package verdict

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

// Expiry findings are evidence, and decide only without an error source,
// when something is expired now in a window that reaches now (ADR-0014).
func TestExpiries(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	certNow := Expiry{Kind: "certificate", Subject: "mockpay:8443", Expires: t0.Add(-30 * 24 * time.Hour), ExpiredNow: true}
	certInWindow := Expiry{Kind: "certificate", Subject: "mockpay:8443", Expires: t0.Add(5 * time.Minute)} // renewed since
	expiredTLS := repeatSamples(30, fingerprint.Sample{Time: t0, Service: "wallet-service", Outbound: true, ServerAddress: "mockpay",
		Message: "tls: failed to verify certificate: x509: certificate has expired or is not yet valid"})
	errorsUp := &traffic.Result{WindowErrorRate: 0.40, BaselineErrorRate: 0.01, WindowBuckets: 3, BaselineBuckets: 3, WindowRequests: 300, Reason: "requests 1x"}
	major := ProviderIncident{Provider: "mockpay", Name: "x", Impact: "major", Start: t0}

	tests := []struct {
		name     string
		in       Input
		label    string
		conf     Confidence
		evidence []string
		absent   []string
	}{
		{
			"expiry verdict from errors names the matching certificate",
			Input{Errors: rs.Group(expiredTLS), Expiries: []Expiry{certNow}, WindowReachesNow: true},
			"EXTERNAL / expiry", ConfidenceHigh,
			[]string{"certificate mockpay:8443 expired at 2026-10-27 09:00 UTC and was still expired when checked, matching the expiry errors"}, nil,
		},
		{
			"no error source, expired now, window reaches now: expiry at low",
			Input{NoErrorSource: true, Traffic: errorsUp, Expiries: []Expiry{certNow}, WindowReachesNow: true, ProviderIncidents: []ProviderIncident{major}},
			"EXTERNAL / expiry", ConfidenceLow,
			[]string{"certificate mockpay:8443 is expired now, while errors rose", "rests on the expiry check"},
			[]string{"matching the expiry errors"}, // there were no errors to match
		},
		{
			"no error source, past window: expired now says nothing about then",
			Input{NoErrorSource: true, Traffic: errorsUp, Expiries: []Expiry{certNow}, WindowReachesNow: false},
			"UNKNOWN", ConfidenceLow,
			[]string{"no error source is configured", "certificate mockpay:8443 expired"}, nil,
		},
		{
			"no error source, expired in the window but renewed since: no decision",
			Input{NoErrorSource: true, Traffic: errorsUp, Expiries: []Expiry{certInWindow}, WindowReachesNow: true},
			"UNKNOWN", ConfidenceLow,
			[]string{"certificate mockpay:8443 expired at 2026-11-26 09:05 UTC"}, []string{"still expired"},
		},
		{
			"a failed check is named but does not cap confidence",
			Input{Errors: rs.Group(expiredTLS), Missing: Missing{Expiry: true}},
			"EXTERNAL / expiry", ConfidenceHigh,
			[]string{"an expiry check failed"}, nil,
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
