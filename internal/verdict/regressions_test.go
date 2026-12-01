package verdict

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/traffic"
)

// Regression tests for bugs found by the 1 Dec 2026 bug hunt, all on the
// no-error-source path (ADR-0012..0014).

var regStart = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

func majorAcmepay() []ProviderIncident {
	return []ProviderIncident{{Provider: "acmepay", Name: "degraded", Impact: "major", Start: regStart}}
}

func TestNoErrorSourceRegressions(t *testing.T) {
	noHistory := traffic.Analyze([]traffic.Bucket{{Start: regStart, Requests: 100, Errors: 6}}, nil, traffic.DefaultConfig())
	if noHistory.BaselineBuckets != 0 {
		t.Fatalf("setup: got baseline buckets %d", noHistory.BaselineBuckets)
	}
	rose := traffic.Result{WindowBuckets: 6, BaselineBuckets: 6, WindowRequests: 600, Factor: 1, WindowErrorRate: 0.3, BaselineErrorRate: 0.01}
	flat := traffic.Result{WindowBuckets: 6, BaselineBuckets: 6, WindowRequests: 600, Factor: 1, WindowErrorRate: 0.01, BaselineErrorRate: 0.01}
	surge := traffic.Result{WindowBuckets: 6, BaselineBuckets: 6, WindowRequests: 3600, Factor: 6, IsSpike: true, WindowErrorRate: 0.01, BaselineErrorRate: 0.01,
		Reason: "web: requests 6x"}
	// Near-idle: 1 failure in 9 requests over 3 buckets is 11%, from 0%.
	idle := traffic.Result{WindowBuckets: 3, BaselineBuckets: 3, WindowRequests: 9, Factor: 1, WindowErrorRate: 1.0 / 9, BaselineErrorRate: 0}
	cert := Expiry{Kind: "certificate", Subject: "old.example", Expires: regStart.Add(-48 * time.Hour), ExpiredNow: true}
	domain := Expiry{Kind: "domain", Subject: "acmepay.example", Expires: regStart.Add(-time.Hour), ExpiredNow: true}

	tests := []struct {
		name         string
		in           Input
		wantSide     Side
		wantCause    Cause
		wantEvidence string // substring of some evidence line, when set
	}{
		{
			// A missing baseline used to read as 0%, so 6% "rose".
			name: "no baseline, major incident",
			in: Input{Traffic: &noHistory, Missing: Missing{Traffic: true},
				ProviderIncidents: majorAcmepay()},
			wantSide: SideUnknown,
		},
		{
			name:     "no baseline, expired certificate",
			in:       Input{Traffic: &noHistory, WindowReachesNow: true, Expiries: []Expiry{cert}},
			wantSide: SideUnknown,
		},
		{
			name:      "rise over a real baseline, expired certificate",
			in:        Input{Traffic: &rose, WindowReachesNow: true, Expiries: []Expiry{cert}},
			wantSide:  SideExternal,
			wantCause: CauseExpiry,
		},
		{
			// ADR-0014 rule 3: only a certificate or credential decides.
			name:     "expired domain does not decide",
			in:       Input{Traffic: &rose, WindowReachesNow: true, Expiries: []Expiry{domain}},
			wantSide: SideUnknown,
		},
		{
			// Traffic is the strongest service only; the rise is on another.
			name: "rise on another service, major incident",
			in: Input{Traffic: &flat, ServiceTraffic: map[string]traffic.Result{"web": flat, "orders": rose},
				ProviderIncidents: majorAcmepay()},
			wantSide:     SideExternal,
			wantCause:    CauseDependency,
			wantEvidence: "orders: error rate 30.0% vs 1.0% at baseline",
		},
		{
			// A surge on web must not be called while orders' errors rose.
			name: "surge on one service, errors rose on another",
			in: Input{Traffic: &surge, ServiceTraffic: map[string]traffic.Result{"web": surge, "orders": rose},
				ProviderIncidents: majorAcmepay()},
			wantSide:  SideExternal,
			wantCause: CauseDependency,
		},
		{
			name:      "surge with every service steady",
			in:        Input{Traffic: &surge, ServiceTraffic: map[string]traffic.Result{"web": surge, "orders": flat}},
			wantSide:  SideExternal,
			wantCause: CauseTraffic,
		},
		{
			// One failure on a near-idle service must not block a surge
			// (independent review of #58).
			name:      "surge, near-idle service had one failure",
			in:        Input{Traffic: &surge, ServiceTraffic: map[string]traffic.Result{"web": surge, "cron": idle}},
			wantSide:  SideExternal,
			wantCause: CauseTraffic,
		},
		{
			// Nor count as errors rising next to a major provider incident.
			name: "near-idle failure is not a rise",
			in: Input{Traffic: &flat, ServiceTraffic: map[string]traffic.Result{"web": flat, "cron": idle},
				ProviderIncidents: majorAcmepay()},
			wantSide: SideUnknown,
		},
		{
			// A service with no baseline cannot block a surge.
			name:      "surge, other service has no baseline",
			in:        Input{Traffic: &surge, ServiceTraffic: map[string]traffic.Result{"web": surge, "new": noHistory}},
			wantSide:  SideExternal,
			wantCause: CauseTraffic,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.in.NoErrorSource = true
			r := Decide(tt.in, DefaultConfig())
			if r.Side != tt.wantSide || r.Cause != tt.wantCause {
				t.Fatalf("got %s (%s), want %s/%s: %v", r.Label(), r.Confidence, tt.wantSide, tt.wantCause, r.Evidence)
			}
			if tt.wantEvidence != "" && !strings.Contains(strings.Join(r.Evidence, "\n"), tt.wantEvidence) {
				t.Errorf("evidence lacks %q: %v", tt.wantEvidence, r.Evidence)
			}
		})
	}
}
