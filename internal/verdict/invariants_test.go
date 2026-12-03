package verdict

import (
	"fmt"
	"math/rand/v2"
	"reflect"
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

// templates are one sample per cause class, taken from the S1–S8 scenarios so
// the lab rules classify each as intended.
var templates = map[fingerprint.Class]fingerprint.Sample{
	fingerprint.ClassCode: {
		Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError",
		Message: "runtime error: index out of range [3] with length 3",
	},
	fingerprint.ClassDependency: {
		Service: "wallet-service", Outbound: true, HTTPStatus: 503, ServerAddress: "mockpay",
		Message: "HTTP 503 ServiceUnavailable: Payments are temporarily unavailable.",
	},
	fingerprint.ClassAccount: {
		Service: "wallet-service", Outbound: true, HTTPStatus: 402, ServerAddress: "mockpay",
		Message: "mockpay rejected the charge: HTTP 402 AccountSuspended",
	},
	fingerprint.ClassLimit: {
		Service: "wallet-service", Outbound: true, HTTPStatus: 429, ServerAddress: "mockpay",
		Message: "HTTP 429 RateLimited: Too many requests.",
	},
	fingerprint.ClassExpiry: {
		Service: "wallet-service", Outbound: true, ServerAddress: "mockpay",
		Message: `Post "https://mockpay:8443/v1/charges": tls: failed to verify certificate: x509: certificate has expired or is not yet valid`,
	},
}

var templateClasses = []fingerprint.Class{
	fingerprint.ClassCode, fingerprint.ClassDependency, fingerprint.ClassAccount,
	fingerprint.ClassLimit, fingerprint.ClassExpiry,
}

// genCase is the raw material of one generated input, kept so a property can
// rebuild the input with one thing changed.
type genCase struct {
	counts  map[fingerprint.Class]int
	changes []event.Event
	surge   float64 // traffic multiplier; 0 means no traffic result
	missing Missing
}

func genInput(r *rand.Rand) genCase {
	c := genCase{counts: make(map[fingerprint.Class]int)}
	// One to three classes, so both clear and mixed error pictures appear.
	for range 1 + r.IntN(3) {
		cl := templateClasses[r.IntN(len(templateClasses))]
		c.counts[cl] += 1 + r.IntN(40)
	}
	for i := range r.IntN(3) {
		svc := []string{"orders-service", "wallet-service", "storefront"}[r.IntN(3)]
		before := time.Duration(1+r.IntN(90)) * time.Minute
		c.changes = append(c.changes, deployEvent(fmt.Sprintf("dep-%d", i), svc, "Deployed "+svc, t0.Add(-before)))
	}
	if r.IntN(3) == 0 {
		c.surge = []float64{1, 1.5, 3, 5}[r.IntN(4)]
	}
	c.missing = Missing{
		Traffic:        r.IntN(8) == 0,
		BaselineErrors: r.IntN(8) == 0,
		Changes:        r.IntN(8) == 0,
	}
	return c
}

// samples turns per-class counts into samples, in a fixed class order.
func (c genCase) samples() []fingerprint.Sample {
	var out []fingerprint.Sample
	for _, cl := range templateClasses {
		s := templates[cl]
		s.Time = t0
		out = append(out, repeatSamples(c.counts[cl], s)...)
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
	return in
}

func (c genCase) String() string {
	return fmt.Sprintf("counts=%v changes=%d surge=%v missing=%+v", c.counts, len(c.changes), c.surge, c.missing)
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

// TestInvariantUnrelatedNoise: adding a little noise of a class that is not
// the top class never turns UNKNOWN into a side, and never raises a verdict's
// strength. Noise only dilutes the leading class, so it cannot be evidence
// for any side.
func TestInvariantUnrelatedNoise(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	forCases(t, func(t *testing.T, r *rand.Rand, c genCase) {
		before := c.build(t, rs)
		if before.Errors.Total < 20 {
			t.Skip("too few errors for a little noise to stay little")
		}
		top := before.Errors.Groups[0].Class
		var noise fingerprint.Class
		for _, cl := range r.Perm(len(templateClasses)) {
			if templateClasses[cl] != top {
				noise = templateClasses[cl]
				break
			}
		}
		n := 1 + r.IntN(before.Errors.Total/10)
		noisy := c
		noisy.counts = make(map[fingerprint.Class]int, len(c.counts)+1)
		for k, v := range c.counts {
			noisy.counts[k] = v
		}
		noisy.counts[noise] += n
		after := noisy.build(t, rs)
		// The added class must stay a minor one, or it is not noise.
		if after.Errors.Shares[noise] >= 0.25 {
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
		without := c
		without.changes = nil
		a := Decide(without.build(t, rs), cfg)
		if a.Side != SideExternal {
			t.Skip("not EXTERNAL without changes")
		}
		with := c
		svc := []string{"orders-service", "wallet-service", "storefront"}[r.IntN(3)]
		with.changes = append([]event.Event{deployEvent("dep-x", svc, "Deployed "+svc, t0.Add(-time.Duration(1+r.IntN(30))*time.Minute))}, c.changes...)
		b := Decide(with.build(t, rs), cfg)
		if b.Side == SideExternal && strength(b) > strength(a) {
			t.Fatalf("%v: adding a change raised %s to %s", c, describe(a), describe(b))
		}
	})
}

// TestInvariantLosingASourceNeverStrengthens: marking one more input as
// missing (its source failed) never raises a verdict's strength. Less
// evidence can only make the verdict weaker or leave it as it was.
func TestInvariantLosingASourceNeverStrengthens(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	lose := []struct {
		name string
		f    func(*genCase)
	}{
		{"errors", func(c *genCase) { c.missing.Errors = true }},
		{"traffic", func(c *genCase) { c.missing.Traffic = true }},
		{"baseline errors", func(c *genCase) { c.missing.BaselineErrors = true }},
		{"changes", func(c *genCase) { c.missing.Changes = true }},
	}
	forCases(t, func(t *testing.T, _ *rand.Rand, c genCase) {
		a := Decide(c.build(t, rs), cfg)
		for _, l := range lose {
			lost := c
			l.f(&lost)
			b := Decide(lost.build(t, rs), cfg)
			if strength(b) > strength(a) {
				t.Errorf("%v: losing %s raised %s to %s", c, l.name, describe(a), describe(b))
			}
		}
	})
}
