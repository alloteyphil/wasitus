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
	surge   float64 // traffic multiplier; 0 means no traffic result
	// baselineScale, when > 0, gives the input a baseline error mix: the
	// window's class counts times this scale (so the mix is unchanged, the
	// pure-surge path), with one extra class when baselineShift is set.
	baselineScale float64
	baselineShift bool
	missing       Missing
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
	if r.IntN(3) == 0 {
		c.surge = []float64{1, 1.5, 3, 5}[r.IntN(4)]
	}
	if r.IntN(2) == 0 {
		c.baselineScale = []float64{0.5, 1, 2}[r.IntN(3)]
		c.baselineShift = r.IntN(3) == 0
	}
	c.missing = Missing{
		Traffic:        r.IntN(8) == 0,
		BaselineErrors: r.IntN(8) == 0,
		Changes:        r.IntN(8) == 0,
	}
	return c
}

func randomChange(r *rand.Rand, id string) event.Event {
	svc := services[r.IntN(len(services))]
	before := time.Duration(1+r.IntN(90)) * time.Minute
	return deployEvent(id, svc, "Deployed "+svc, t0.Add(-before))
}

func (c genCase) clone() genCase {
	c.counts = maps.Clone(c.counts)
	c.changes = append([]event.Event(nil), c.changes...)
	return c
}

// samples turns per-kind counts into samples, in a fixed kind order.
func (c genCase) samples() []fingerprint.Sample {
	var out []fingerprint.Sample
	for _, k := range kinds {
		s := templates[k]
		s.Time = t0
		out = append(out, repeatSamples(c.counts[k], s)...)
	}
	return out
}

func (c genCase) build(t *testing.T, rs *fingerprint.RuleSet) Input {
	t.Helper()
	errs := rs.Group(c.samples())
	in := Input{Errors: errs, Missing: c.missing}
	if len(c.changes) > 0 {
		svc := ""
		if len(errs.Groups) > 0 {
			svc = errs.Groups[0].Service
		}
		in.Candidates = correlate.Rank(correlate.Symptom{Start: t0, Service: svc}, c.changes, correlate.DefaultWeights())
	}
	if c.surge > 0 && !c.missing.Traffic {
		in.Traffic = makeTrafficResult(t, c.surge)
	}
	if c.baselineScale > 0 && !c.missing.BaselineErrors {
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
	return fmt.Sprintf("counts=%v changes=%d surge=%v baseline=%v shift=%v missing=%+v",
		c.counts, len(c.changes), c.surge, c.baselineScale, c.baselineShift, c.missing)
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
		"EXTERNAL / traffic high",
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
