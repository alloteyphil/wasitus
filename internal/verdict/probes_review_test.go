package verdict

import (
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector/probe"
	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

func fromCollector(provider string, steps []probe.StepValue, first time.Time) ProbeHistory {
	h := ProbeHistory{Provider: provider, Target: "https://api." + provider + ".example/ping",
		Hosts: []string{"api." + provider + ".example"}, First: first, Steps: make([]ProbeStep, len(steps))}
	for i, s := range steps {
		switch s {
		case probe.StepFail:
			h.Steps[i] = ProbeFail
		case probe.StepPass:
			h.Steps[i] = ProbePass
		}
	}
	runs, _ := probe.FindRuns(steps, first, 2*time.Minute)
	for _, r := range runs {
		h.Runs = append(h.Runs, ProbeRun{Start: r.Start, End: r.End, AlreadyFailing: r.AlreadyFailing})
	}
	return h
}

func risingAt(m int) map[string]traffic.Result {
	return map[string]traffic.Result{
		"storefront": {WindowErrorRate: 0.2, BaselineErrorRate: 0.01, WindowBuckets: 12, BaselineBuckets: 12,
			WindowRequests: 1200, ExpectedRequests: 1200, FirstRiseBucket: t0.Add(time.Duration(m) * time.Minute)},
	}
}

// Review regression (R1): a probe failing all along, split by a scrape gap,
// must not seem to start failing at the rise.
func TestProbeReviewGapRestartsPermanentlyBrokenProbe(t *testing.T) {
	first := t0.Add(-time.Hour)
	steps := make([]probe.StepValue, 121)
	for i := range steps {
		steps[i] = probe.StepFail
	}
	for m := 26; m <= 28; m++ {
		steps[m+60] = probe.StepMissing
	}
	broken := fromCollector("mockpay", steps, first)
	in := Input{NoErrorSource: true, ServiceTraffic: risingAt(30), Probes: []ProbeHistory{broken, probeHistory("lab-control", nil)},
		FirstSymptom: t0, WindowEnd: t0.Add(time.Hour), TrafficBucket: 5 * time.Minute}
	got := Decide(in, DefaultConfig())
	if got.Cause == CauseDependency {
		t.Errorf("a probe failing since before the history began, split by a scrape gap, decided %s at %s", got.Label(), got.Confidence)
	}
}

// Review regression (R2): a 3-minute provider blip in one noisy bucket must
// not become the rise and hide the real one (and the deploy before it).
func TestProbeReviewNoisyFirstBucketHidesTheRealRise(t *testing.T) {
	tcfg := traffic.DefaultConfig()
	var window, history []traffic.Bucket
	for i := 0; i < 12; i++ {
		b := traffic.Bucket{Start: t0.Add(time.Duration(i) * 5 * time.Minute), Requests: 20}
		switch {
		case i == 0:
			b.Errors = 2
		case i >= 6:
			b.Errors = 10
		}
		window = append(window, b)
	}
	for d := 1; d <= 7; d++ {
		for i := -12; i < 24; i++ {
			history = append(history, traffic.Bucket{Start: t0.Add(-time.Duration(d)*24*time.Hour + time.Duration(i)*5*time.Minute), Requests: 20})
		}
	}
	res := traffic.Analyze(window, history, tcfg)
	if want := t0.Add(30 * time.Minute); !res.FirstRiseBucket.Equal(want) {
		t.Fatalf("FirstRiseBucket = %v, want the sustained rise at %v (%s)", res.FirstRiseBucket, want, res.Reason)
	}
	in := Input{NoErrorSource: true, ServiceTraffic: map[string]traffic.Result{"storefront": res},
		Probes:       []ProbeHistory{probeHistory("mockpay", [][2]int{{1, 4}}), probeHistory("lab-control", nil)},
		FirstSymptom: t0, WindowEnd: t0.Add(time.Hour), TrafficBucket: tcfg.BucketSize}
	deploy := deployEvent("sf-v9", "storefront", "Deploy storefront v9", t0.Add(28*time.Minute))
	end, svcs, _ := RiseEnd(in)
	for _, s := range svcs {
		in.RiseCandidates = append(in.RiseCandidates,
			correlate.Rank(correlate.Symptom{Start: end, Service: s}, []event.Event{deploy}, correlate.DefaultWeights())...)
	}
	got := Decide(in, DefaultConfig())
	if got.Cause == CauseDependency && got.Confidence != ConfidenceLow {
		t.Errorf("a 3-minute provider blip at 09:01 decided %s at %s for a rise that began at 09:30 after a deploy at 09:28", got.Label(), got.Confidence)
	}
}

// Review regression (R3): a provider that recovered before our errors rose
// cannot have caused them.
func TestProbeReviewRunEndedBeforeRiseStillDecides(t *testing.T) {
	in := Input{NoErrorSource: true, ServiceTraffic: risingAt(30),
		Probes:       []ProbeHistory{probeHistory("mockpay", [][2]int{{25, 27}}), probeHistory("lab-control", nil)},
		FirstSymptom: t0, WindowEnd: t0.Add(time.Hour), TrafficBucket: 5 * time.Minute}
	got := Decide(in, DefaultConfig())
	if got.Cause == CauseDependency && got.Confidence == ConfidenceMedium {
		t.Errorf("a run that ended (09:27) before the rise bucket (09:30) decided %s at medium", got.Label())
	}
}
