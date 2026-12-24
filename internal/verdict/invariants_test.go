package verdict

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

// Invariant (property) tests for Decide, from docs/PLAN.md "Trust in the
// verdict". Two bug hunts (PRs #58 and #61) found rules that blamed the
// wrong side or claimed too much confidence after they were called safe, so
// these check the safety claims directly on many generated inputs instead of
// a few hand-picked ones. Every new verdict rule has to keep them passing.
//
// The generator is seeded, so a failure always reproduces: the message names
// the seed and the input.

const invariantCases = 400

// kind names a sample template. It is a cause class, except denied, which is
// an account error (AccessDenied) that the verdict treats apart because it
// usually follows our own change.
type kind string

const (
	kindCode       = kind(fingerprint.ClassCode)
	kindDependency = kind(fingerprint.ClassDependency)
	kindAccount    = kind(fingerprint.ClassAccount)
	kindLimit      = kind(fingerprint.ClassLimit)
	kindExpiry     = kind(fingerprint.ClassExpiry)
	kindDenied     = kind("denied")
)

var kinds = []kind{kindCode, kindDependency, kindAccount, kindLimit, kindExpiry, kindDenied}

// templates are one sample per kind, taken from the S1–S8 scenarios and the
// AccessDenied test so the lab rules classify each as intended.
var templates = map[kind]fingerprint.Sample{
	kindCode: {
		Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError",
		Message: "runtime error: index out of range [3] with length 3",
	},
	kindDependency: {
		Service: "wallet-service", Outbound: true, HTTPStatus: 503, ServerAddress: "mockpay",
		Message: "HTTP 503 ServiceUnavailable: Payments are temporarily unavailable.",
	},
	kindAccount: {
		Service: "wallet-service", Outbound: true, HTTPStatus: 402, ServerAddress: "mockpay",
		Message: "mockpay rejected the charge: HTTP 402 AccountSuspended",
	},
	kindLimit: {
		Service: "wallet-service", Outbound: true, HTTPStatus: 429, ServerAddress: "mockpay",
		Message: "HTTP 429 RateLimited: Too many requests.",
	},
	kindExpiry: {
		Service: "wallet-service", Outbound: true, ServerAddress: "mockpay",
		Message: `Post "https://mockpay:8443/v1/charges": tls: failed to verify certificate: x509: certificate has expired or is not yet valid`,
	},
	kindDenied: {
		Service: "orders-service", HTTPStatus: 500,
		Message: "operation error S3: GetObject, api error AccessDenied: Access Denied",
	},
}

var services = []string{"orders-service", "wallet-service", "storefront"}

// genCase is the raw material of one generated input, kept so a property can
// rebuild the input with one thing changed.
type genCase struct {
	counts  map[kind]int
	changes []event.Event
	// surge is the overall traffic factor (requests over expected); 0 means
	// no traffic result. errRise is how far the window's error rate is above
	// the baseline's, and recent marks a short (recent-window) baseline.
	surge   float64
	errRise float64
	recent  bool
	// svcTraffic is per-service traffic (Input.ServiceTraffic).
	svcTraffic []svcTraffic
	// baselineScale, when > 0, gives the input a baseline error mix: the
	// window's class counts times this scale (so the mix is unchanged, the
	// pure-surge path), with one extra class when baselineShift is set.
	baselineScale float64
	baselineShift bool
	// mixScale is Input.BaselineScale (window over lookback): above 0 the
	// mix check is the growth rule (ADR-0019); 0 keeps shares only.
	mixScale float64
	// noErrorSource: only a traffic source is configured (ADR-0012); the
	// counts are then not read at all.
	noErrorSource bool
	// incident is a status-page incident's impact ("" for none; ADR-0013).
	incident string
	// expiryKind is an expired item's kind ("" for none; ADR-0014).
	expiryKind string
	expiredNow bool
	reachesNow bool
	missing    Missing
	// logsOnly reads the same errors from logs (Input.NoClientSpans): each
	// loses its client span's host, and a dependency error reads dependencyLog.
	logsOnly      bool
	dependencyLog string
}

type svcTraffic struct {
	svc     string
	factor  float64
	errRise float64
}

func genInput(r *rand.Rand) genCase {
	c := genCase{counts: make(map[kind]int)}
	// One to three kinds, so both clear and mixed error pictures appear.
	// Small counts are common, so the high-confidence floor is crossed often.
	for range 1 + r.IntN(3) {
		c.counts[kinds[r.IntN(len(kinds))]] += 1 + r.IntN(30)
	}
	for i := range r.IntN(3) {
		c.changes = append(c.changes, randomChange(r, fmt.Sprintf("dep-%d", i)))
	}
	rises := []float64{0, 0.01, 0.06, 0.2}
	if r.IntN(2) == 0 {
		c.surge = []float64{1, 1.5, 3, 5}[r.IntN(4)]
		c.errRise = rises[r.IntN(len(rises))]
		c.recent = r.IntN(4) == 0
	}
	for _, svc := range services {
		if r.IntN(5) == 0 {
			c.svcTraffic = append(c.svcTraffic, svcTraffic{svc, []float64{1, 3}[r.IntN(2)], rises[r.IntN(len(rises))]})
		}
	}
	if r.IntN(2) == 0 {
		c.baselineScale = []float64{0.5, 1, 2}[r.IntN(3)]
		c.baselineShift = r.IntN(3) == 0
	}
	c.noErrorSource = r.IntN(4) == 0
	c.incident = []string{"", "", "minor", "major"}[r.IntN(4)]
	if r.IntN(3) == 0 {
		c.expiryKind = []string{"certificate", "domain", "credential"}[r.IntN(3)]
		c.expiredNow = r.IntN(2) == 0
		c.reachesNow = r.IntN(2) == 0
	}
	c.missing = Missing{
		Traffic:        r.IntN(8) == 0,
		BaselineErrors: r.IntN(8) == 0,
		Changes:        r.IntN(8) == 0,
	}
	// Drawn last, so the cases above stay as they were before ADR-0019.
	c.mixScale = []float64{0, 0.5, 1}[r.IntN(3)]
	return c
}

// trafficResult is a traffic comparison over six 5-minute buckets of 600
// expected requests each, at a 0.5% baseline error rate. It is built
// directly, not through traffic.Analyze, so the generator can set the error
// rate and the kind of baseline; Decide reads only these fields.
func trafficResult(factor, errRise float64, recent bool) traffic.Result {
	const buckets, perBucket, baseRate = 6, 600, 0.005
	return traffic.Result{
		Factor:            factor,
		WindowRequests:    int(factor * perBucket * buckets),
		ExpectedRequests:  perBucket * buckets,
		WindowErrorRate:   baseRate + errRise,
		BaselineErrorRate: baseRate,
		IsSpike:           factor >= traffic.DefaultConfig().SpikeFactor,
		RecentBaseline:    recent,
		Reason:            fmt.Sprintf("requests %.1fx expected", factor),
		WindowBuckets:     buckets,
		BaselineBuckets:   buckets,
	}
}

func randomChange(r *rand.Rand, id string) event.Event {
	svc := services[r.IntN(len(services))]
	before := time.Duration(1+r.IntN(90)) * time.Minute
	return deployEvent(id, svc, "Deployed "+svc, t0.Add(-before))
}

func (c genCase) clone() genCase {
	c.counts = maps.Clone(c.counts)
	c.changes = append([]event.Event(nil), c.changes...)
	c.svcTraffic = append([]svcTraffic(nil), c.svcTraffic...)
	return c
}

// samples turns per-kind counts into samples, in a fixed kind order.
func (c genCase) samples() []fingerprint.Sample {
	var out []fingerprint.Sample
	for _, k := range kinds {
		s := templates[k]
		s.Time = t0
		if c.logsOnly {
			s.Outbound, s.ServerAddress = false, ""
			if k == kindDependency {
				s.Message = c.dependencyLog
			}
		}
		out = append(out, repeatSamples(c.counts[k], s)...)
	}
	return out
}

func (c genCase) build(t *testing.T, rs *fingerprint.RuleSet) Input {
	t.Helper()
	var errs fingerprint.Report
	if !c.noErrorSource {
		errs = rs.Group(c.samples())
	}
	in := Input{Errors: errs, Missing: c.missing, NoErrorSource: c.noErrorSource, BaselineScale: c.mixScale,
		NoClientSpans: c.logsOnly}
	if len(c.changes) > 0 {
		svc := ""
		if len(errs.Groups) > 0 {
			svc = errs.Groups[0].Service
		}
		in.Candidates = correlate.Rank(correlate.Symptom{Start: t0, Service: svc}, c.changes, correlate.DefaultWeights())
	}
	// A failed traffic source loses the overall and the per-service results.
	if !c.missing.Traffic {
		if c.surge > 0 {
			tr := trafficResult(c.surge, c.errRise, c.recent)
			in.Traffic = &tr
		}
		for _, s := range c.svcTraffic {
			if in.ServiceTraffic == nil {
				in.ServiceTraffic = make(map[string]traffic.Result)
			}
			in.ServiceTraffic[s.svc] = trafficResult(s.factor, s.errRise, false)
		}
	}
	if c.incident != "" {
		in.ProviderIncidents = []ProviderIncident{{
			Provider: "mockpay", Name: "Payments degraded", Impact: c.incident,
			Start: t0.Add(-5 * time.Minute), Hosts: []string{"mockpay"},
		}}
	}
	if c.expiryKind != "" {
		in.Expiries = []Expiry{{Kind: c.expiryKind, Subject: "mockpay:8443", Expires: t0.Add(-time.Hour), ExpiredNow: c.expiredNow}}
		in.WindowReachesNow = c.reachesNow
	}
	if c.baselineScale > 0 && !c.missing.BaselineErrors && !c.noErrorSource {
		in.BaselineErrors = make(map[fingerprint.Class]int)
		for _, g := range errs.Groups {
			in.BaselineErrors[g.Class] += int(float64(g.Count)*c.baselineScale + 0.5)
		}
		if c.baselineShift {
			in.BaselineErrors[fingerprint.ClassDependency] += 20
		}
	}
	return in
}

func (c genCase) String() string {
	return fmt.Sprintf("counts=%v changes=%d surge=%v rise=%v recent=%v svc=%v baseline=%v shift=%v mixScale=%v noErrSrc=%v incident=%q expiry=%q now=%v/%v missing=%+v",
		c.counts, len(c.changes), c.surge, c.errRise, c.recent, c.svcTraffic, c.baselineScale, c.baselineShift, c.mixScale,
		c.noErrorSource, c.incident, c.expiryKind, c.expiredNow, c.reachesNow, c.missing)
}

// strength orders verdicts: UNKNOWN below any side, then by confidence.
func strength(r Result) int {
	if r.Side == SideUnknown {
		return 0
	}
	switch r.Confidence {
	case ConfidenceLow:
		return 1
	case ConfidenceMedium:
		return 2
	case ConfidenceHigh:
		return 3
	}
	return 0
}

func describe(r Result) string { return fmt.Sprintf("%s %s", r.Label(), r.Confidence) }

// forCases runs check on invariantCases generated inputs, each with its own
// seed so a failure names the one to replay.
func forCases(t *testing.T, check func(t *testing.T, r *rand.Rand, c genCase)) {
	t.Helper()
	for seed := range uint64(invariantCases) {
		r := rand.New(rand.NewPCG(seed, 0x5eed))
		c := genInput(r)
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) { check(t, r, c) })
	}
}

// TestInvariantGeneratorReach guards the generator itself: if a change to it
// stopped producing a kind of verdict, the properties below would quietly
// test less.
func TestInvariantGeneratorReach(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	seen := make(map[string]bool)
	for seed := range uint64(invariantCases) {
		c := genInput(rand.New(rand.NewPCG(seed, 0x5eed)))
		seen[describe(Decide(c.build(t, rs), cfg))] = true
	}
	for _, want := range []string{
		"UNKNOWN low",
		"OUR_SIDE / change high", "OUR_SIDE / change medium",
		"EXTERNAL / dependency high", "EXTERNAL / dependency medium",
		"EXTERNAL / account high", "EXTERNAL / limit high", "EXTERNAL / expiry high",
		"EXTERNAL / traffic high", "EXTERNAL / traffic medium",
		// Only without an error source (ADR-0013, ADR-0014).
		"EXTERNAL / dependency low", "EXTERNAL / expiry low",
	} {
		if !seen[want] {
			t.Errorf("generator never produced %q; produced %v", want, slices.Sorted(maps.Keys(seen)))
		}
	}
}

// TestInvariantDeterministic: the same input always gives the same verdict,
// evidence order included (ADR-0004).
func TestInvariantDeterministic(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, _ *rand.Rand, c genCase) {
		in := c.build(t, rs)
		a, b := Decide(in, cfg), Decide(in, cfg)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%v: two runs differ:\n%+v\n%+v", c, a, b)
		}
	})
}

// TestInvariantUnrelatedNoise: adding a little noise of another class than
// the top one never turns UNKNOWN into a side, and never raises a verdict's
// strength. Noise only dilutes the leading class, so it cannot be evidence
// for any side.
func TestInvariantUnrelatedNoise(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		if c.noErrorSource {
			t.Skip("no error samples to add noise to")
		}
		before := c.build(t, rs)
		// The top class, as Decide ranks it (several groups can share a
		// class, so the largest group need not be of the top class).
		topClass := rankClasses(before.Errors)[0].Class
		var noise kind
		for _, i := range r.Perm(len(kinds)) {
			// AccessDenied is account class, so it is never unrelated to an
			// account top, and plain account errors are not unrelated to it.
			k := kinds[i]
			if k == kindDenied {
				if topClass != fingerprint.ClassAccount {
					noise = k
					break
				}
				continue
			}
			if fingerprint.Class(k) != topClass {
				noise = k
				break
			}
		}
		n := 1 + r.IntN(max(1, before.Errors.Total/10))
		noisy := c.clone()
		noisy.counts[noise] += n
		after := noisy.build(t, rs)
		// The added class must stay a minor one, or it is not noise.
		noiseClass := fingerprint.Class(noise)
		if noise == kindDenied {
			noiseClass = fingerprint.ClassAccount
		}
		if after.Errors.Shares[noiseClass] >= 0.25 {
			t.Skip("noise class not minor in this case")
		}
		a, b := Decide(before, cfg), Decide(after, cfg)
		if strength(b) > strength(a) {
			t.Fatalf("%v + %d %s errors: %s became %s", c, n, noise, describe(a), describe(b))
		}
	})
}

// TestInvariantChangeNeverStrengthensExternal: recording a change before the
// incident never raises the confidence of an EXTERNAL verdict. A change is
// evidence for our side, never for a provider's.
func TestInvariantChangeNeverStrengthensExternal(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		without := c.clone()
		without.changes = nil
		a := Decide(without.build(t, rs), cfg)
		if a.Side != SideExternal {
			t.Skip("not EXTERNAL without changes")
		}
		with := c.clone()
		with.changes = append([]event.Event{randomChange(r, "dep-x")}, c.changes...)
		b := Decide(with.build(t, rs), cfg)
		if b.Side == SideExternal && strength(b) > strength(a) {
			t.Fatalf("%v: adding a change raised %s to %s", c, describe(a), describe(b))
		}
	})
}

// TestInvariantLosingASourceNeverStrengthens: losing one more input (its
// source failed, so its data is gone or partial and it is marked missing)
// never raises a verdict's strength. Less evidence can only make the verdict
// weaker or leave it as it was.
func TestInvariantLosingASourceNeverStrengthens(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	lose := []struct {
		name string
		f    func(*rand.Rand, *genCase)
	}{
		{"errors", func(_ *rand.Rand, c *genCase) { c.missing.Errors = true }},
		// build drops the traffic result when traffic is missing, and the
		// baseline mix when baseline errors are missing.
		{"traffic", func(_ *rand.Rand, c *genCase) { c.missing.Traffic = true }},
		{"baseline errors", func(_ *rand.Rand, c *genCase) { c.missing.BaselineErrors = true }},
		{"changes", func(r *rand.Rand, c *genCase) {
			// A failed change source loses some changes, not all of them.
			c.missing.Changes = true
			var kept []event.Event
			for _, e := range c.changes {
				if r.IntN(2) == 0 {
					kept = append(kept, e)
				}
			}
			c.changes = kept
		}},
	}
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		a := Decide(c.build(t, rs), cfg)
		for _, l := range lose {
			lost := c.clone()
			l.f(r, &lost)
			b := Decide(lost.build(t, rs), cfg)
			if strength(b) > strength(a) {
				t.Errorf("%v: losing %s raised %s to %s", c, l.name, describe(a), describe(b))
			}
		}
	})
}

// TestInvariantNoErrorSource: with only a traffic source (ADR-0012), wasitus
// cannot tell our failures from a provider's, so it never blames our side and
// never claims high confidence, whatever else it was given.
func TestInvariantNoErrorSource(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, _ *rand.Rand, c genCase) {
		if !c.noErrorSource {
			t.Skip("has an error source")
		}
		got := Decide(c.build(t, rs), cfg)
		if got.Side == SideOurSide || got.Confidence == ConfidenceHigh || got.Change != nil {
			t.Fatalf("%v: no error source gave %s (change %v)", c, describe(got), got.Change != nil)
		}
	})
}

// TestInvariantRecentBaselineSurgeNeverHigh: a traffic surge measured against
// the recent window (too little daily history) ignores time of day, so it is
// never called at high confidence.
func TestInvariantRecentBaselineSurgeNeverHigh(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		// Random cases rarely line up a clean surge (spike, steady error
		// rate, unchanged mix), so turn each one into a recent-window surge
		// big enough for high, keeping its errors, changes and the rest.
		s := c.clone()
		s.surge = []float64{5, 8}[r.IntN(2)]
		s.errRise = []float64{0, 0.01}[r.IntN(2)]
		s.recent = true
		s.baselineScale, s.baselineShift = 1, false
		s.svcTraffic = nil
		s.missing.Traffic, s.missing.BaselineErrors = false, false
		got := Decide(s.build(t, rs), cfg)
		if got.Cause == CauseTraffic && got.Confidence == ConfidenceHigh {
			t.Fatalf("%v: recent-window surge gave %s", s, describe(got))
		}
	})
}

// TestInvariantStatusPagesAndExpiriesOnlyAddEvidence: when the errors were
// read, a provider's status page (ADR-0013) and expiry checks (ADR-0014) are
// evidence only: removing them leaves side, cause and confidence unchanged.
func TestInvariantStatusPagesAndExpiriesOnlyAddEvidence(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, _ *rand.Rand, c genCase) {
		if c.noErrorSource || (c.incident == "" && c.expiryKind == "") {
			t.Skip("no error source, or nothing to remove")
		}
		bare := c.clone()
		bare.incident, bare.expiryKind = "", ""
		a, b := Decide(c.build(t, rs), cfg), Decide(bare.build(t, rs), cfg)
		if describe(a) != describe(b) {
			t.Fatalf("%v: with status page/expiry %s, without %s", c, describe(a), describe(b))
		}
	})
}

// TestInvariantSurgeShareOnlyRemovesSurges (ADR-0019 decision 3): the surge
// share is one more condition on a surge, so with it a run is a surge only
// if it is also one without it (SurgeMinAddedShare 0), and anything that is
// not a surge either way is decided the same.
func TestInvariantSurgeShareOnlyRemovesSurges(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	off := cfg
	off.SurgeMinAddedShare = 0
	forCases(t, func(t *testing.T, _ *rand.Rand, c genCase) {
		in := c.build(t, rs)
		with, without := Decide(in, cfg), Decide(in, off)
		if with.Cause == CauseTraffic && describe(with) != describe(without) {
			t.Fatalf("%v: surge with the share (%s) but %s without it", c, describe(with), describe(without))
		}
		if without.Cause != CauseTraffic && describe(with) != describe(without) {
			t.Fatalf("%v: not a surge without the share (%s), but %s with it", c, describe(without), describe(with))
		}
	})
}

// TestInvariantGrowthOffSpikesNeverMakesASurge (ADR-0019 decision 3): more
// added requests on a service that did not spike, with its error rate
// steady, never turn a run that is not a surge into one.
func TestInvariantGrowthOffSpikesNeverMakesASurge(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		before := Decide(c.build(t, rs), cfg)
		if before.Cause == CauseTraffic {
			return
		}
		s := c.clone()
		s.svcTraffic = append(s.svcTraffic, svcTraffic{"background-" + fmt.Sprint(r.IntN(3)), []float64{1.5, 2, 2.9}[r.IntN(3)], 0})
		if after := Decide(s.build(t, rs), cfg); after.Cause == CauseTraffic {
			t.Fatalf("%v: adding growth on a service that did not spike gave %s (was %s)", s, describe(after), describe(before))
		}
	})
}
