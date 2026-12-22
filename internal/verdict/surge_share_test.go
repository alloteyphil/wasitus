package verdict

import (
	"strings"
	"testing"

	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

// svcResult is a per-service traffic result over 6 buckets with no errors:
// enough volume that its error rate counts, and a spike at 3x or more.
func svcResult(window, expected int) traffic.Result {
	factor := float64(window) / float64(expected)
	return traffic.Result{
		Factor:           factor,
		WindowRequests:   window,
		ExpectedRequests: expected,
		IsSpike:          factor >= traffic.DefaultConfig().SpikeFactor,
		RecentBaseline:   true,
		Reason:           "requests above the recent median",
		WindowBuckets:    6,
		BaselineBuckets:  24,
	}
}

// TestSurgeShare pins ADR-0019 decision 3 with the bench's two runs and the
// edges of the rule.
func TestSurgeShare(t *testing.T) {
	tests := []struct {
		name      string
		services  map[string]traffic.Result
		wantSurge bool
		wantLine  string // evidence that must appear when it is a surge
	}{
		{
			// bench pass 2 homepage-flood.r1, four of its services (the whole
			// run: 58671 of 58760 added, 99.8%).
			name: "surge carried by the entry services",
			services: map[string]traffic.Result{
				"frontend":       svcResult(48422, 9300),
				"frontend-proxy": svcResult(24397, 4848),
				"cart":           svcResult(2469, 2457),
				"flagd":          svcResult(11035, 10959),
			},
			wantSurge: true,
			wantLine:  "frontend, frontend-proxy carried 99.9% of the added requests",
		},
		{
			// bench pass 1 payment-failure: flagd 5.1x while everything grew
			// about 2x on a low recent baseline.
			name: "a lone downstream spike while every service doubled",
			services: map[string]traffic.Result{
				"flagd":           svcResult(9966, 1950),
				"frontend":        svcResult(27020, 14063),
				"frontend-proxy":  svcResult(26530, 13304),
				"product-catalog": svcResult(8379, 4085),
			},
			wantSurge: false,
		},
		{
			name: "exactly half of the added requests",
			services: map[string]traffic.Result{
				"storefront": svcResult(4000, 1000), // +3000, spike
				"orders":     svcResult(5000, 2000), // +3000, 2.5x
			},
			wantSurge: true,
			wantLine:  "storefront carried 50.0% of the added requests",
		},
		{
			// The limit ADR-0019 names: an edge surge that fans out into
			// several downstream services, each under 3x, adding more in
			// total than the edge itself. It abstains (option J would fix it).
			name: "a surge that fans out into a deep call graph",
			services: map[string]traffic.Result{
				"edge":     svcResult(4000, 1000), // +3000, 4x
				"catalog":  svcResult(2500, 1000), // +1500, 2.5x
				"currency": svcResult(2500, 1000),
				"ads":      svcResult(2500, 1000),
			},
			wantSurge: false,
		},
		{
			// Its expected count is unknown, not zero.
			name: "a busy service with no baseline does not hide the surge",
			services: map[string]traffic.Result{
				"storefront":  svcResult(10000, 2000),
				"new-service": {WindowRequests: 20000, WindowBuckets: 6, Reason: "no history"},
			},
			wantSurge: true,
			wantLine:  "storefront carried 100.0% of the added requests",
		},
		{
			name:      "no per-service results: the check passes, as before",
			services:  nil,
			wantSurge: true,
		},
		{
			name: "no service above its baseline: the check passes",
			services: map[string]traffic.Result{
				"storefront": svcResult(900, 1000),
			},
			wantSurge: true,
		},
	}
	cfg := DefaultConfig()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			overall := svcResult(6000, 1000)
			in := Input{
				Errors:         fingerprint.Report{},
				Traffic:        &overall,
				ServiceTraffic: tt.services,
			}
			got := Decide(in, cfg)
			if isSurge := got.Cause == CauseTraffic; isSurge != tt.wantSurge {
				t.Fatalf("surge = %v (%s), want %v; evidence:\n%s", isSurge, describe(got), tt.wantSurge, strings.Join(got.Evidence, "\n"))
			}
			if tt.wantLine != "" && !strings.Contains(strings.Join(got.Evidence, "\n"), tt.wantLine) {
				t.Errorf("evidence missing %q:\n%s", tt.wantLine, strings.Join(got.Evidence, "\n"))
			}
			// The same rule holds without an error source (traffic only).
			in.Errors, in.NoErrorSource = fingerprint.Report{}, true
			if noSrc := Decide(in, cfg); (noSrc.Cause == CauseTraffic) != tt.wantSurge {
				t.Errorf("no error source: %s, want surge %v", describe(noSrc), tt.wantSurge)
			}
		})
	}
}

// TestSurgeMinAddedShareValidated: the share is a fraction in [0, 1].
func TestSurgeMinAddedShareValidated(t *testing.T) {
	for _, v := range []float64{-0.1, 1.1} {
		cfg := DefaultConfig()
		cfg.SurgeMinAddedShare = v
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "surge min added share") {
			t.Errorf("SurgeMinAddedShare %v: Validate() = %v, want an error naming it", v, err)
		}
	}
}

// TestGrowthMixAdmitsFloodWithFallingErrors: with Input.BaselineScale set,
// homepage-flood.r1's mix (code share up 16 points, count far below the
// lookback's rate) no longer blocks the surge; without it, it does
// (ADR-0019 decision 2).
func TestGrowthMixAdmitsFloodWithFallingErrors(t *testing.T) {
	rs := labRules(t)
	var samples []fingerprint.Sample
	for range 13 {
		samples = append(samples, fingerprint.Sample{Time: t0, Service: "frontend", HTTPStatus: 500, Message: "nil pointer dereference"})
	}
	for range 3 {
		samples = append(samples, fingerprint.Sample{Time: t0, Service: "frontend", Outbound: true, HTTPStatus: 503, ServerAddress: "mockpay", Message: "HTTP 503 ServiceUnavailable"})
	}
	overall := svcResult(48422, 9300)
	in := Input{
		Errors:         rs.Group(samples),
		Traffic:        &overall,
		BaselineErrors: map[fingerprint.Class]int{fingerprint.ClassCode: 688, fingerprint.ClassDependency: 366},
	}
	cfg := DefaultConfig()
	if got := Decide(in, cfg); got.Cause == CauseTraffic {
		t.Fatalf("shares only: %s, want no surge (code share rose 16 points)", describe(got))
	}
	in.BaselineScale = 0.5
	got := Decide(in, cfg)
	if got.Cause != CauseTraffic {
		t.Fatalf("growth rule: %s, want a surge; evidence:\n%s", describe(got), strings.Join(got.Evidence, "\n"))
	}
	if ev := strings.Join(got.Evidence, "\n"); !strings.Contains(ev, "no error class rose above its baseline rate") {
		t.Errorf("evidence does not state the growth rule:\n%s", ev)
	}
}
