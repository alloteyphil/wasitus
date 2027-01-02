// Package verdict combines error-fingerprint groups, traffic spike analysis,
// and correlated change candidates into a deterministic verdict: OUR_SIDE,
// EXTERNAL, or UNKNOWN, together with a confidence level and the evidence lines
// that produced it (see docs/adr/0004-deterministic-verdict.md).
//
// Precedence (with DefaultConfig):
//
//  1. Traffic surge (EXTERNAL / traffic): traffic is a confirmed spike against
//     baseline, the error mix is unchanged (including zero errors), and the
//     error rate rose by at most SurgeMaxErrorRateIncrease (2 points), so a
//     retry storm after a bad deploy is not mistaken for a surge. With
//     Input.BaselineScale set, a class changes the mix only if its share
//     rose by more than MixTolerance and its count is above its baseline
//     rate (ADR-0019; more lenient than shares alone, never stricter). The
//     services that spiked must carry at least SurgeMinAddedShare (50%) of
//     the window's added requests (ADR-0019), so a lone downstream spike
//     while every service grew a little is not a surge.
//  2. External error class (EXTERNAL / account | limit | expiry | dependency):
//     one external class has at least MinErrorSamples errors and holds at
//     least DominanceShare (60%) of all errors — even if a recent deploy
//     happened (scenario S7).
//  3. Our side (OUR_SIDE / change): the code class has at least
//     MinErrorSamples errors and holds at least DominanceShare (60%), and at
//     least one correlated change scores at least MinChangeScore (0.60).
//     When only an unread error mix before the window kept rule 1 from
//     deciding, the result is UNKNOWN instead (ADR-0022).
//  4. Unknown (UNKNOWN): evidence is absent, below MinErrorSamples, split so
//     no class dominates (scenario S8), or code errors occurred with no
//     change scoring at least MinChangeScore. Top classes and change
//     candidates are returned for human inspection.
//
// Missing inputs (Input.Missing) are never read as "nothing found". If the
// window's error samples are missing, Decide returns UNKNOWN before any rule
// above runs. If traffic, baseline errors, or a change source are missing,
// the rules run on what was read, each gap is named in Evidence, and
// confidence is capped at medium.
//
// Without client spans (Input.NoClientSpans, an error source with only logs)
// nothing shows who a failed call went to (ADR-0024). Rule 3 then blames a
// change only when the code errors still hold DominanceShare once those that
// could be a provider's (fingerprint.Report.MaybeProvider) are left out, and
// a verdict from error classes is at most medium. Rule 1 is unchanged.
//
// When nothing compared the traffic (Input.SurgeUnchecked), a change is blamed
// only when the errors of a kind that was not logged before it still hold
// DominanceShare: a surge makes older errors grow (ADR-0026).
//
// Without an error source (Input.NoErrorSource, Prometheus only) the order
// is: traffic surge, then a certificate or credential expired now
// (ADR-0014), then a provider's probe that started failing at the rise
// (ADR-0015 rule 4), then a provider's declared major incident (ADR-0013),
// then UNKNOWN. Status pages, expiry findings and probe failure runs are
// evidence on every verdict; probes of several providers failing together
// mean our outbound network may be at fault, so they decide nothing and cap
// an EXTERNAL / dependency verdict from error samples at low.
//
// Decide is a pure function with no I/O or clock access; the same input always
// produces the same result and evidence lines.
package verdict
