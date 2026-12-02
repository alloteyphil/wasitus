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

// probeHistory is a provider's history from an hour before t0 to an hour
// after, passing except during runs (minutes after t0; end stillFailing:
// failing at the end) and missing during gaps.
const stillFailing = 1000

func probeHistory(provider string, runs [][2]int, gaps ...[2]int) ProbeHistory {
	h := ProbeHistory{Provider: provider, Target: "https://api." + provider + ".example/ping",
		Hosts: []string{"api." + provider + ".example"}, First: t0.Add(-time.Hour), Steps: make([]ProbeStep, 121)}
	for i := range h.Steps {
		h.Steps[i] = ProbePass
	}
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	for _, r := range runs {
		run := ProbeRun{Start: at(r[0]), AlreadyFailing: r[0] <= -60}
		last := 60
		if r[1] != stillFailing {
			end := at(r[1])
			run.End = &end
			last = r[1] // the pulled-back end; a step later still failed
		}
		for m := r[0]; m <= last; m++ {
			h.Steps[m+60] = ProbeFail
		}
		h.Runs = append(h.Runs, run)
	}
	for _, g := range gaps {
		for m := g[0]; m < g[1]; m++ {
			h.Steps[m+60] = ProbeMissing
		}
	}
	return h
}

func TestProbes(t *testing.T) {
	cfg := DefaultConfig()
	// storefront's errors rose from the 09:30 bucket (an S2-like outage).
	rising := map[string]traffic.Result{
		"storefront": {WindowErrorRate: 0.2, BaselineErrorRate: 0.01, WindowBuckets: 12, BaselineBuckets: 12,
			WindowRequests: 1200, ExpectedRequests: 1200, FirstRiseBucket: t0.Add(30 * time.Minute)},
		"orders-service": {WindowErrorRate: 0.01, BaselineErrorRate: 0.01, WindowBuckets: 12, BaselineBuckets: 12,
			WindowRequests: 1200, ExpectedRequests: 1200},
	}
	mockpay := probeHistory("mockpay", [][2]int{{31, 38}})
	control := probeHistory("lab-control", nil)
	smsgw := probeHistory("smsgw", [][2]int{{32, 37}})
	base := func(probes ...ProbeHistory) Input {
		return Input{NoErrorSource: true, ServiceTraffic: rising, Probes: probes,
			FirstSymptom: t0, WindowEnd: t0.Add(time.Hour), TrafficBucket: 5 * time.Minute}
	}
	deploy := deployEvent("orders-v2", "orders-service", "Deploy orders-service v1.4.0", t0.Add(25*time.Minute))
	// Ranked against the first symptom (the window start), the deploy is
	// not a candidate at all (Candidates stays empty); ranked against the
	// rise, it is.
	withDeploy := base(mockpay, control)
	sameService := correlate.Rank(correlate.Symptom{Start: t0.Add(30 * time.Minute), Service: "orders-service"},
		[]event.Event{deploy}, correlate.DefaultWeights())
	if len(sameService) == 0 || sameService[0].Score < cfg.MinChangeScore {
		t.Fatalf("test deploy scores %v, want at least %v", sameService, cfg.MinChangeScore)
	}
	withDeploy.RiseCandidates = sameService

	expired := base(mockpay, control)
	expired.Expiries = []Expiry{{Kind: "certificate", Subject: "api.mockpay.example:443", Expires: t0.Add(-time.Hour), ExpiredNow: true}}
	expired.WindowReachesNow = true

	incident := base(mockpay, control)
	incident.ProviderIncidents = []ProviderIncident{{Provider: "mockpay", Name: "API errors", Impact: "major", Start: t0.Add(29 * time.Minute)}}

	failedQuery := base(mockpay, ProbeHistory{Provider: "lab-control", Failed: true})
	failedQuery.Missing.Probes = true

	missingChanges := base(mockpay, control)
	missingChanges.Missing.Changes = true

	togetherWithIncident := base(mockpay, smsgw, control)
	togetherWithIncident.ProviderIncidents = incident.ProviderIncidents

	tests := []struct {
		name     string
		in       Input
		label    string
		conf     Confidence
		evidence []string
		absent   []string
	}{
		{
			"S2 on Prometheus with a healthy comparison: medium",
			base(mockpay, control),
			"EXTERNAL / dependency", ConfidenceMedium,
			[]string{
				"storefront: error rate 20.0% vs 1.0% at baseline",
				"mockpay probe started failing at 09:31 UTC, as errors began to rise (from 2026-11-26 09:30 UTC)",
				"lab-control probe stayed healthy over the same time",
				"mockpay probe failed from 2026-11-26 09:31 to 09:38 UTC",
			},
			[]string{"came before the rise"},
		},
		{
			"no comparison probe: low",
			base(mockpay),
			"EXTERNAL / dependency", ConfidenceLow,
			[]string{"no other provider's probe stayed healthy", "outbound network is not ruled out"}, nil,
		},
		{
			"comparison with gaps: low",
			base(mockpay, probeHistory("lab-control", nil, [2]int{31, 34})),
			"EXTERNAL / dependency", ConfidenceLow,
			[]string{"no other provider's probe stayed healthy"}, nil,
		},
		{
			"comparison with a small gap still counts",
			base(mockpay, probeHistory("lab-control", nil, [2]int{33, 34})),
			"EXTERNAL / dependency", ConfidenceMedium, nil, nil,
		},
		{
			"failed comparison query: low, named, no cap",
			failedQuery,
			"EXTERNAL / dependency", ConfidenceLow,
			[]string{"probe history could not be read (lab-control), so a provider failure may be missing"}, nil,
		},
		{
			"a deploy before the rise: low, and named",
			withDeploy,
			"EXTERNAL / dependency", ConfidenceLow,
			[]string{"Deploy orders-service v1.4.0 at 09:25 UTC came before or during the rise", "lab-control probe stayed healthy"}, nil,
		},
		{
			"a change source failed: low",
			missingChanges,
			"EXTERNAL / dependency", ConfidenceLow,
			[]string{"a change source could not be read, so a change before or during the rise cannot be ruled out"}, nil,
		},
		{
			// Our deploy broke things at 09:30; the provider blipped later.
			"a probe failure after the rise is only evidence",
			base(probeHistory("mockpay", [][2]int{{45, 49}}), control),
			"UNKNOWN", ConfidenceLow,
			[]string{"no error source is configured", "mockpay probe failed from 2026-11-26 09:45 to 09:49 UTC"}, nil,
		},
		{
			// Review regression (B2): a run that began long before the rise
			// is not lined up with it, so it stays evidence.
			"a probe failing since long before the rise does not decide",
			base(probeHistory("mockpay", [][2]int{{-50, 40}}), control),
			"UNKNOWN", ConfidenceLow,
			[]string{"mockpay probe failed from 2026-11-26 08:10 to 09:40 UTC"}, nil,
		},
		{
			// Review regression (B2): a permanently broken probe (a wrong
			// URL) failing since the history began is never blamed.
			"a probe already failing when the history began does not decide",
			base(probeHistory("mockpay", [][2]int{{-60, stillFailing}}), control),
			"UNKNOWN", ConfidenceLow,
			[]string{"mockpay probe failing from before 2026-11-26 08:00 UTC, still failing"}, nil,
		},
		{
			"a run starting 5 minutes before the rise decides",
			base(probeHistory("mockpay", [][2]int{{25, 40}}), control),
			"EXTERNAL / dependency", ConfidenceMedium, nil, nil,
		},
		{
			"a run starting just before that does not",
			base(probeHistory("mockpay", [][2]int{{24, 40}}), control),
			"UNKNOWN", ConfidenceLow, nil, nil,
		},
		{
			// A broken probe does not make a real outage look like an
			// outbound network failure: it did not start near the rise.
			"a long-failing probe does not count as failing together",
			base(mockpay, probeHistory("smsgw", [][2]int{{-60, stillFailing}}), control),
			"EXTERNAL / dependency", ConfidenceMedium, nil,
			[]string{"failed together"},
		},
		{
			"a run still failing at the end counts",
			base(probeHistory("mockpay", [][2]int{{29, stillFailing}}), control),
			"EXTERNAL / dependency", ConfidenceMedium,
			[]string{"mockpay probe failing from 2026-11-26 09:29 UTC, still failing at the end of its history"}, nil,
		},
		{
			"several providers failing together near the rise decide nothing",
			base(mockpay, smsgw, control),
			"UNKNOWN", ConfidenceLow,
			[]string{"probes to several providers (mockpay, smsgw) failed together; check our outbound network"}, nil,
		},
		{
			"together, a status page may still decide",
			togetherWithIncident,
			"EXTERNAL / dependency", ConfidenceLow,
			[]string{"mockpay declared a major incident", "failed together"},
			[]string{"probe started failing at"},
		},
		{
			// smsgw and lab-control fail together 20 minutes after the
			// rise: unrelated to it.
			"unrelated joint failures late in the window change nothing",
			base(mockpay, probeHistory("smsgw", [][2]int{{50, 55}}), probeHistory("lab-control", [][2]int{{50, 55}})),
			"EXTERNAL / dependency", ConfidenceMedium, nil,
			[]string{"failed together"},
		},
		{
			"an expired certificate comes before the probe",
			expired,
			"EXTERNAL / expiry", ConfidenceLow,
			[]string{"is expired now", "mockpay probe failed from"}, nil,
		},
		{
			"probe and status page: the probe decides, the page is evidence",
			incident,
			"EXTERNAL / dependency", ConfidenceMedium,
			[]string{"mockpay probe started failing at 09:31", `mockpay's status page reported "API errors" (major)`}, nil,
		},
		{
			"no rise: nothing to decide",
			Input{NoErrorSource: true, Probes: []ProbeHistory{mockpay, control}, FirstSymptom: t0, WindowEnd: t0.Add(time.Hour)},
			"UNKNOWN", ConfidenceLow,
			[]string{"mockpay probe failed from"}, nil,
		},
		{
			"runs long before the first symptom are not listed",
			base(probeHistory("mockpay", [][2]int{{-40, -30}, {31, 38}}), control),
			"EXTERNAL / dependency", ConfidenceMedium, nil,
			[]string{"08:20"},
		},
		{
			"a failed query with no history is still named",
			Input{NoErrorSource: true, Missing: Missing{Probes: true}},
			"UNKNOWN", ConfidenceLow,
			[]string{"probe history could not be read, so a provider failure may be missing"}, nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(tt.in, cfg)
			if got.Label() != tt.label || got.Confidence != tt.conf {
				t.Errorf("got %s (%s), want %s (%s)\nevidence:\n%s", got.Label(), got.Confidence, tt.label, tt.conf, strings.Join(got.Evidence, "\n"))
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

// With error samples, the class rules decide; probes add evidence, say when
// the failing probe is the failing dependency (rule 3), and cap a
// dependency verdict at low when several providers failed together (rule 2).
func TestProbesWithErrorSamples(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	paymentDown := rs.Group(repeatSamples(40, fingerprint.Sample{Time: t0.Add(30 * time.Minute), Service: "wallet-service", Outbound: true,
		HTTPStatus: 503, ServerAddress: "api.mockpay.example", Message: "503 Service Unavailable"}))
	mockpay := probeHistory("mockpay", [][2]int{{31, 38}})
	smsgw := probeHistory("smsgw", [][2]int{{32, 37}})
	in := func(probes ...ProbeHistory) Input {
		return Input{Errors: paymentDown, Probes: probes, FirstSymptom: t0.Add(30 * time.Minute), WindowEnd: t0.Add(time.Hour)}
	}
	plain := Decide(in(), cfg)
	if plain.Label() != "EXTERNAL / dependency" || plain.Confidence != ConfidenceHigh {
		t.Fatalf("without probes: %s (%s), want EXTERNAL / dependency (high)", plain.Label(), plain.Confidence)
	}

	got := Decide(in(mockpay, probeHistory("lab-control", nil)), cfg)
	if got.Confidence != ConfidenceHigh || !strings.Contains(strings.Join(got.Evidence, "\n"),
		"mockpay probe failed from 2026-11-26 09:31 to 09:38 UTC, matching the failing dependency") {
		t.Errorf("matching probe: %s (%s)\n%s", got.Label(), got.Confidence, strings.Join(got.Evidence, "\n"))
	}

	got = Decide(in(smsgw), cfg)
	if j := strings.Join(got.Evidence, "\n"); got.Confidence != ConfidenceHigh || strings.Contains(j, "matching") || !strings.Contains(j, "smsgw probe failed") {
		t.Errorf("other provider's probe: %s (%s)\n%s", got.Label(), got.Confidence, j)
	}

	got = Decide(in(mockpay, smsgw), cfg)
	j := strings.Join(got.Evidence, "\n")
	if got.Label() != "EXTERNAL / dependency" || got.Confidence != ConfidenceLow ||
		!strings.Contains(j, "check our outbound network") || !strings.Contains(j, "capped at low") || strings.Contains(j, "matching the failing") {
		t.Errorf("failing together: %s (%s)\n%s", got.Label(), got.Confidence, j)
	}

	// A late joint failure, outside 5 minutes before to 15 after the first
	// symptom, does not cap.
	late := Decide(in(probeHistory("mockpay", [][2]int{{50, 55}}), probeHistory("smsgw", [][2]int{{50, 55}})), cfg)
	if late.Confidence != ConfidenceHigh {
		t.Errorf("late joint failure: %s (%s)\n%s", late.Label(), late.Confidence, strings.Join(late.Evidence, "\n"))
	}

	// A failed probe query never caps confidence (not part of Missing.Any).
	failed := in(ProbeHistory{Provider: "mockpay", Failed: true})
	failed.Missing.Probes = true
	if got := Decide(failed, cfg); got.Confidence != ConfidenceHigh || !strings.Contains(strings.Join(got.Evidence, "\n"), "probe history could not be read (mockpay)") {
		t.Errorf("failed probe query: %s (%s)\n%s", got.Label(), got.Confidence, strings.Join(got.Evidence, "\n"))
	}
	if (Missing{Probes: true}).Any() {
		t.Error("Missing.Probes must not count in Any")
	}
}

func TestFirstRise(t *testing.T) {
	r := func(rate float64, rise time.Time) traffic.Result {
		return traffic.Result{WindowErrorRate: rate, BaselineErrorRate: 0.01, WindowBuckets: 12, BaselineBuckets: 12,
			WindowRequests: 1200, ExpectedRequests: 1200, FirstRiseBucket: rise}
	}
	tests := []struct {
		name string
		in   Input
		want time.Time
		svc  string
		ok   bool
	}{
		{"earliest across rising services", Input{ServiceTraffic: map[string]traffic.Result{
			"a": r(0.2, t0.Add(20*time.Minute)), "b": r(0.2, t0.Add(10*time.Minute))}}, t0.Add(10 * time.Minute), "a,b", true},
		// b's own bucket rose, but its window-wide rate did not: it cannot set the rise.
		{"only services whose errors rose", Input{ServiceTraffic: map[string]traffic.Result{
			"a": r(0.2, t0.Add(20*time.Minute)), "b": r(0.03, t0.Add(10*time.Minute))}}, t0.Add(20 * time.Minute), "a", true},
		{"a nearly idle service cannot set it", Input{ServiceTraffic: map[string]traffic.Result{
			"a": {WindowErrorRate: 0.5, WindowBuckets: 12, BaselineBuckets: 12, WindowRequests: 30, FirstRiseBucket: t0}}}, time.Time{}, "", false},
		{"traffic alone", Input{Traffic: func() *traffic.Result { x := r(0.2, t0); return &x }()}, t0, "", true},
		// As in risingErrors, the overall result counts alongside the services.
		{"overall result with services", Input{ServiceTraffic: map[string]traffic.Result{"a": r(0.01, time.Time{})},
			Traffic: func() *traffic.Result { x := r(0.2, t0); return &x }()}, t0, "", true},
		{"no rise bucket", Input{ServiceTraffic: map[string]traffic.Result{"a": r(0.2, time.Time{})}}, time.Time{}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at, svcs, ok := FirstRise(tt.in)
			if svc := strings.Join(svcs, ","); !at.Equal(tt.want) || svc != tt.svc || ok != tt.ok {
				t.Errorf("FirstRise = %v, %q, %v; want %v, %q, %v", at, svc, ok, tt.want, tt.svc, tt.ok)
			}
		})
	}
}

func TestRiseEnd(t *testing.T) {
	in := Input{ServiceTraffic: map[string]traffic.Result{"a": {WindowErrorRate: 0.2, BaselineErrorRate: 0.01, WindowBuckets: 12,
		BaselineBuckets: 12, WindowRequests: 1200, FirstRiseBucket: t0}}}
	if end, svcs, ok := RiseEnd(in); !ok || !end.Equal(t0.Add(5*time.Minute)) || len(svcs) != 1 {
		t.Errorf("RiseEnd = %v, %v, %v; want the end of the default 5-minute bucket", end, svcs, ok)
	}
	in.TrafficBucket = time.Minute
	if end, _, _ := RiseEnd(in); !end.Equal(t0.Add(time.Minute)) {
		t.Errorf("RiseEnd = %v, want a 1-minute bucket's end", end)
	}
	if _, _, ok := RiseEnd(Input{}); ok {
		t.Error("RiseEnd with no rise must report none")
	}
}

func TestRunLine(t *testing.T) {
	end := t0.Add(26 * time.Hour)
	if got := runLine("mockpay", ProbeRun{Start: t0, End: &end, AlreadyFailing: true}); got !=
		"mockpay probe failed from before 2026-11-26 09:00 to 2026-11-27 11:00 UTC" {
		t.Errorf("runLine = %q", got)
	}
}
