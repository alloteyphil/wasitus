package verdict

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

// Side is which side of the system boundary the evidence points to.
type Side string

const (
	SideOurSide  Side = "OUR_SIDE"
	SideExternal Side = "EXTERNAL"
	SideUnknown  Side = "UNKNOWN"
)

// Cause narrows Side to a specific cause category.
type Cause string

const (
	CauseNone       Cause = ""
	CauseChange     Cause = "change"
	CauseDependency Cause = "dependency"
	CauseAccount    Cause = "account"
	CauseLimit      Cause = "limit"
	CauseExpiry     Cause = "expiry"
	CauseTraffic    Cause = "traffic"
)

// Confidence reflects how strongly the evidence supports the verdict.
type Confidence string

const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

// Input bundles the evidence produced by earlier pipeline stages.
type Input struct {
	// Errors is the grouped error fingerprint report for the incident window.
	Errors fingerprint.Report

	// Candidates are the changes correlated against the first symptom. They
	// need not be pre-sorted; Decide orders a copy best-first.
	Candidates []correlate.Candidate

	// Traffic is the optional spike-detection result for the window.
	Traffic *traffic.Result

	// ServiceTraffic is the optional per-service traffic result, keyed by
	// service. Traffic is only the strongest of them, so when this is set the
	// error-rate checks look at every service with a baseline: a surge on
	// one service must not hide errors rising on another.
	ServiceTraffic map[string]traffic.Result

	// BaselineErrors is the optional error count per cause class from the
	// baseline period, used with traffic.ErrorMixStable to distinguish a pure
	// traffic surge (S6) from a spike that triggered new failure modes (S4).
	BaselineErrors map[fingerprint.Class]int

	// BaselineScale is the window's length over the baseline period's
	// (window / lookback), so BaselineErrors × BaselineScale is what the
	// window would hold at the baseline's rate. Above 0, the mix check is
	// traffic.ErrorMixStableGrowth (ADR-0019): a class changes the mix only
	// if it rose. 0 keeps the shares-only traffic.ErrorMixStable.
	BaselineScale float64

	// NoErrorSource means no configured source can return error samples (for
	// example Prometheus only, which counts errors but has no messages). It
	// differs from Missing.Errors, where a source exists but failed. Decide
	// can then only call a traffic surge, at most at medium confidence, and
	// otherwise returns UNKNOWN saying why (ADR-0012).
	NoErrorSource bool

	// NoTrafficSource means no configured source counts requests (for example
	// Loki only), so a surge with steady errors looks like a rise in them, and
	// the evidence says that nobody checked (ADR-0024). It differs from
	// Missing.Traffic, where a source exists but failed. It changes only the
	// evidence; SurgeUnchecked is what changes the verdict.
	NoTrafficSource bool

	// SurgeUnchecked is set when nothing compared the window's requests with
	// earlier ones: there is no traffic source, or it failed or had no data.
	// It holds what is known of the errors before the window, so that a change
	// is not blamed for errors that were there before it and may only have
	// grown with the traffic (ADR-0026). nil when traffic was compared.
	SurgeUnchecked *ErrorHistory

	// NoClientSpans means the error source returns only logs, so nothing
	// shows which host a failed call went to unless its message says so
	// (ADR-0024). Errors that could be a provider's (Errors.MaybeProvider)
	// then do not count towards blaming a change, and a verdict from error
	// classes is at most medium.
	NoClientSpans bool

	// NoChangeSource means no change source (GitHub, changes file) is
	// configured, so "no change before the incident" is unknown rather than
	// read. It keeps the probe rule (ADR-0015 rule 4) at low.
	NoChangeSource bool

	// LateChanges counts recorded changes (one per change ID and source)
	// left out of Candidates because they came after FirstSymptom; the rule
	// is that a rollback or hotfix is not a cause. With no candidate, the
	// evidence names them, so "no changes" does not read as "none at all".
	LateChanges int

	// NotLiveChanges counts recorded changes left out of Candidates because
	// they never reached production (ADR-0022): those within the lookback, at
	// or before FirstSymptom. Every verdict's evidence counts them. Later ones
	// are in LateChanges instead.
	NotLiveChanges int

	// FailedDeploys are production deployments that failed, from the same
	// lookback and scored like Candidates. Whether one reached production is
	// unknown, so it is never blamed; but every verdict's evidence names it
	// (those after FirstSymptom are in LateChanges instead). For code and
	// AccessDenied errors, no other change is blamed when one explains them at
	// least as well (ADR-0022).
	FailedDeploys []correlate.Candidate

	// ProviderIncidents are incidents providers declared on their status
	// pages that overlap the first symptom (ADR-0013). They are evidence,
	// listed on every verdict; only without an error source can a major one
	// decide, at low confidence.
	ProviderIncidents []ProviderIncident

	// Expiries are certificates, domains and credentials found expired in
	// the window, or still expired now in a window that reaches now
	// (ADR-0014). Evidence on every verdict; without an error source, one
	// expired now can decide, at low confidence, when WindowReachesNow.
	Expiries []Expiry
	// WindowReachesNow means the window ends at (about) the time the checks
	// ran, so "expired now" also describes the incident.
	WindowReachesNow bool

	// Probes is each probed provider's history (ADR-0015). Failure runs are
	// evidence on every verdict; without an error source, one provider's
	// run at the rise of errors can decide EXTERNAL / dependency.
	Probes []ProbeHistory
	// FirstSymptom is the earliest symptom in the window (the window start
	// when there is none), and WindowEnd the window's end. Probe evidence
	// and the deciding range use them; zero means unbounded.
	FirstSymptom time.Time
	WindowEnd    time.Time
	// Start says how the incident start (FirstSymptom) was set (ADR-0016):
	// for evidence, and to cap a change that is a candidate only because the
	// start moved later (rule 7). Zero when unknown.
	Start StartInfo
	// RiseCandidates are the changes ranked against the end of the rise
	// bucket (RiseEnd) rather than the first symptom: without an alert the
	// first symptom is the window start, which would hide a deploy just
	// before or during the rise.
	RiseCandidates []correlate.Candidate
	// TrafficBucket is the width of a traffic bucket; 5 minutes when zero.
	TrafficBucket time.Duration

	// Missing records inputs whose source failed or timed out. Decide never
	// reads a missing input as "nothing found": it returns UNKNOWN when the
	// error samples are missing, and otherwise names each gap in Evidence and
	// caps confidence at medium.
	Missing Missing
}

// ErrorKind is "the same error from the same service": a service and a
// signature (fingerprint.Signature). The class is left out, because the same
// error can get another class in another set of samples.
type ErrorKind struct{ Service, Signature string }

// ErrorHistory is what was logged before the window.
type ErrorHistory struct {
	From   time.Time               // the start of the lookback
	First  map[ErrorKind]time.Time // when each kind was first seen since From
	Unread bool                    // the lookback could not be read
}

// Missing flags inputs that could not be read, so their zero values mean
// "unknown" rather than "none observed".
type Missing struct {
	Errors bool // window error samples (spans or logs) were not fully read
	// ErrorsTruncated: there were more window errors than the source may
	// read, so class shares and counts come from part of them (ADR-0022).
	ErrorsTruncated bool
	Traffic         bool // window or baseline traffic was not fully read
	BaselineErrors  bool // the error mix before the window was not fully read
	// BaselineErrorsTruncated is ErrorsTruncated for the error mix before the
	// window.
	BaselineErrorsTruncated bool
	Changes                 bool // at least one change source (GitHub, changes file) failed
	// StatusPages: a status page could not be read. Named in the evidence,
	// but it does not cap confidence: status pages never decide a verdict
	// that has error samples.
	StatusPages bool
	// Expiry: an expiry check failed. Named in the evidence; no cap.
	Expiry bool
	// Probes: probe history could not be read (ADR-0015). Named in the
	// evidence; no cap. The target counts as unknown, never healthy.
	Probes bool
}

// Expiry is one expired item (ADR-0014).
type Expiry struct {
	Kind       string // certificate, domain or credential
	Subject    string
	Expires    time.Time
	ExpiredNow bool // still expired when checked
}

// ProviderIncident is one incident a provider declared on its status page.
type ProviderIncident struct {
	Provider string
	Name     string
	Impact   string // minor, major or critical
	Start    time.Time
	Hosts    []string // lower case; hosts that are this provider
}

// Any reports whether any input is missing.
func (m Missing) Any() bool {
	return m.Errors || m.ErrorsTruncated || m.Traffic || m.BaselineErrors || m.BaselineErrorsTruncated || m.Changes
}

// evidence returns one line per missing input other than Errors, which
// decideMissingErrors reports itself. Without an error source, traffic also
// carries the error counts, so unread traffic hides a rise in errors too.
func (m Missing) evidence(noErrorSource bool) []string {
	var ev []string
	if m.ErrorsTruncated {
		ev = append(ev, "there were too many errors to read them all, so the shares come from part of them")
	}
	switch {
	case m.Traffic && noErrorSource:
		ev = append(ev, "traffic could not be read, so neither a traffic surge nor a rise in errors was checked")
	case m.Traffic:
		ev = append(ev, "traffic could not be read, so a traffic surge was not checked")
	}
	if m.BaselineErrors {
		ev = append(ev, "the error mix before the window could not be read, so a pure traffic surge could not be confirmed")
	}
	if m.BaselineErrorsTruncated {
		ev = append(ev, "there were too many errors before the window to read them all, so the error mix before it comes from part of them")
	}
	if m.Changes {
		ev = append(ev, "a change source could not be read, so recent changes may be missing")
	}
	return ev
}

// ClassShare is one cause class's share of total error samples.
type ClassShare struct {
	Class fingerprint.Class `json:"class"`
	Share float64           `json:"share"` // 0..1
	Count int               `json:"count"`
}

// Result is the deterministic verdict with confidence, supporting evidence,
// and top candidates for human inspection.
type Result struct {
	Side       Side                  `json:"side"`
	Cause      Cause                 `json:"cause,omitempty"`
	Confidence Confidence            `json:"confidence"`
	Evidence   []string              `json:"evidence"`
	Change     *correlate.Candidate  `json:"change,omitempty"`     // blamed change for OUR_SIDE / change
	Candidates []correlate.Candidate `json:"candidates,omitempty"` // top candidates (especially on UNKNOWN)
	TopClasses []ClassShare          `json:"top_classes,omitempty"`
}

// Label returns the human-readable verdict heading, such as
// "OUR_SIDE / change", "EXTERNAL / account", or "UNKNOWN".
func (r Result) Label() string {
	if r.Cause == CauseNone {
		return string(r.Side)
	}
	return fmt.Sprintf("%s / %s", r.Side, r.Cause)
}

const (
	shareEpsilon  = 1e-9
	maxCandidates = 3

	// statusPageErrorRise is how much the 5xx rate must rise over baseline
	// (absolute) before a provider's major incident can decide a verdict
	// without an error source (ADR-0013).
	statusPageErrorRise = 0.05

	// minErrorHistory is how long before a change the errors must have been
	// read to say that a kind of error is new since it (ADR-0026).
	minErrorHistory = 30 * time.Minute
)

// Decide evaluates in against cfg and returns a deterministic verdict. It
// never fails or panics: an invalid cfg yields UNKNOWN with the config error
// in Evidence.
func Decide(in Input, cfg Config) Result {
	if err := cfg.Validate(); err != nil {
		return Result{
			Side:       SideUnknown,
			Confidence: ConfidenceLow,
			Evidence:   []string{"invalid verdict configuration: " + strings.ReplaceAll(err.Error(), "\n", "; ")},
		}
	}

	candidates := sortedCandidates(in.Candidates)
	classes := rankClasses(in.Errors)

	var r Result
	switch {
	case in.NoErrorSource:
		r = withMissing(decideWithoutErrorSource(in, candidates, cfg), in)
	case in.Missing.Errors:
		// Without the window's errors, neither the class shares nor "no new
		// error classes" can be trusted, so no rule below may decide.
		r = decideMissingErrors(in, candidates, classes)
	default:
		r = withMissing(withoutTraffic(withLogsOnly(decide(in, candidates, classes, cfg), in), in), in)
	}
	return withStart(withProbes(withIncidents(withOmittedChanges(r, in), in), in), in)
}

// withOmittedChanges names the recorded changes that no verdict may blame
// (ADR-0022), whatever the verdict: a reader who sees another change blamed
// must know that a failed deployment came near it.
func withOmittedChanges(r Result, in Input) Result {
	failed := sortedCandidates(in.FailedDeploys)
	for _, c := range topN(failed, maxCandidates) {
		r.Evidence = append(r.Evidence, fmt.Sprintf(
			"failed deployment not blamed: %s at %s UTC (score %.2f); it may still have reached production, so check it",
			c.Change.Title, c.Change.Time.UTC().Format("2006-01-02 15:04"), c.Score))
	}
	if n := len(failed) - maxCandidates; n > 0 {
		r.Evidence = append(r.Evidence, fmt.Sprintf("%d more failed deployment(s) in the lookback window", n))
	}
	switch n := in.NotLiveChanges; {
	case n == 1:
		r.Evidence = append(r.Evidence, "1 change that did not reach production is not considered")
	case n > 1:
		r.Evidence = append(r.Evidence, fmt.Sprintf("%d changes that did not reach production are not considered", n))
	}
	return r
}

// likelyFailedDeploy returns the best failed deployment if it scores high
// enough to be blamed had it reached production.
func likelyFailedDeploy(in Input, cfg Config) (correlate.Candidate, bool) {
	failed := sortedCandidates(in.FailedDeploys)
	if len(failed) == 0 || failed[0].Score+shareEpsilon < cfg.MinChangeScore {
		return correlate.Candidate{}, false
	}
	return failed[0], true
}

// outranked reports whether failed explains the errors at least as well as
// the best candidate, so blaming that candidate would be a guess.
func outranked(candidates []correlate.Candidate, failed correlate.Candidate) bool {
	return len(candidates) == 0 || failed.Score+shareEpsilon >= candidates[0].Score
}

const outrankedLine = "a failed deployment explains the errors at least as well as any other change, and whether it reached production is unknown, so no change is blamed"

const unconfirmedSurgeLine = "traffic surged at a steady error rate, but the error mix before the window could not be read, so the surge and the change cannot be told apart and no change is blamed"

// surgeUnconfirmed reports whether only the unread error mix before the window
// keeps the traffic surge rule from deciding. Steady background errors that
// grew with the traffic then look the same as errors a change caused, so no
// change may be blamed (ADR-0022).
func surgeUnconfirmed(in Input, cfg Config) bool {
	return in.Missing.BaselineErrors && in.Traffic != nil && in.Traffic.IsSpike &&
		errorRatesSteady(in, cfg.SurgeMaxErrorRateIncrease) && surgeCarriesGrowth(in, cfg.SurgeMinAddedShare)
}

// surgeNotRuledOut returns why change may not be blamed for the errors of top's
// class when nothing compared the traffic (Input.SurgeUnchecked), or "". Errors
// of a kind that was there before the change may only have grown with the
// traffic, so the others must still hold the dominance share (ADR-0026).
// Without client spans, those others must not be a provider's either.
func surgeNotRuledOut(in Input, top ClassShare, change event.Event, cfg Config) string {
	h := in.SurgeUnchecked
	if h == nil {
		return ""
	}
	const notBlamed = "without request counts to rule out a traffic surge, no change is blamed"
	if h.Unread {
		return fmt.Sprintf("the errors before the window could not be read, so these may be older than %q; %s", change.Title, notBlamed)
	}
	if read := change.Time.Sub(h.From); read < minErrorHistory {
		return fmt.Sprintf("errors were read from only %d minutes before %q, too few to say that these are new since it; %s",
			int(max(read, 0)/time.Minute), change.Title, notBlamed)
	}
	older, newer := 0, 0
	for _, g := range in.Errors.Groups {
		if g.Class != top.Class {
			continue
		}
		first, seen := h.First[ErrorKind{g.Service, g.Signature}]
		if g.First.Before(change.Time) || seen && first.Before(change.Time) {
			older += g.Count
			continue
		}
		newer += g.Count
		if in.NoClientSpans {
			newer -= g.MaybeProvider
		}
	}
	if older == 0 || newer >= cfg.MinErrorSamples && float64(newer)/float64(in.Errors.Total)+shareEpsilon >= cfg.DominanceShare {
		return ""
	}
	return fmt.Sprintf("%d of %d errors are of a kind already logged before %q; %s", older, in.Errors.Total, change.Title, notBlamed)
}

// withIncidents lists each provider incident in r's Evidence (ADR-0013): it
// never changes a verdict here. When the verdict is EXTERNAL / dependency and
// the failing dependency's errors name the provider or one of its hosts, the
// line says the incident matches it.
func withIncidents(r Result, in Input) Result {
	for _, inc := range in.ProviderIncidents {
		line := fmt.Sprintf("%s's status page reported %q (%s) from %s UTC",
			inc.Provider, inc.Name, inc.Impact, inc.Start.UTC().Format("2006-01-02 15:04"))
		if r.Cause == CauseDependency && dependencyNames(in.Errors, inc) {
			line += ", matching the failing dependency"
		}
		r.Evidence = append(r.Evidence, line)
	}
	if in.Missing.StatusPages {
		r.Evidence = append(r.Evidence, "a status page could not be read, so a provider incident may be missing")
	}
	for _, e := range in.Expiries {
		line := fmt.Sprintf("%s %s expired at %s UTC", e.Kind, e.Subject, e.Expires.UTC().Format("2006-01-02 15:04"))
		if e.ExpiredNow {
			line += " and was still expired when checked"
		}
		// Only when errors were classified: without an error source the
		// verdict came from this very check.
		if r.Cause == CauseExpiry && !in.NoErrorSource {
			line += ", matching the expiry errors"
		}
		r.Evidence = append(r.Evidence, line)
	}
	if in.Missing.Expiry {
		r.Evidence = append(r.Evidence, "an expiry check failed, so an expired certificate, domain or credential may be missing")
	}
	return r
}

// dependencyNames reports whether a dependency-class error group's calls went
// to the incident's provider (a peer host equal to one of its hosts, or whose
// first label is the provider name), or its text names the provider or a host.
func dependencyNames(rep fingerprint.Report, inc ProviderIncident) bool {
	provider := strings.ToLower(inc.Provider)
	names := append([]string{provider}, inc.Hosts...)
	for _, g := range rep.Groups {
		if g.Class != fingerprint.ClassDependency {
			continue
		}
		for _, p := range g.Peers {
			if slices.Contains(inc.Hosts, p) || strings.Split(p, ".")[0] == provider {
				return true
			}
		}
		text := strings.ToLower(g.Signature + " " + strings.Join(g.Examples, " "))
		for _, n := range names {
			if n != "" && strings.Contains(text, n) {
				return true
			}
		}
	}
	return false
}

// majorIncident returns the first major or critical provider incident.
func majorIncident(in Input) (ProviderIncident, bool) {
	for _, inc := range in.ProviderIncidents {
		if inc.Impact == "major" || inc.Impact == "critical" {
			return inc, true
		}
	}
	return ProviderIncident{}, false
}

// withMissing names each of in's missing inputs in r's Evidence and caps
// confidence at medium, because a missing input could have changed the
// verdict.
func withMissing(r Result, in Input) Result {
	m := in.Missing
	if !m.Any() {
		return r
	}
	r.Evidence = append(r.Evidence, m.evidence(in.NoErrorSource)...)
	if r.Confidence == ConfidenceHigh {
		r.Confidence = ConfidenceMedium
	}
	return r
}

// withoutTraffic says that a surge was not checked when no source counts
// requests. It leaves confidence alone: the one error source without traffic
// has only logs, so withLogsOnly already caps it at medium.
func withoutTraffic(r Result, in Input) Result {
	if in.NoTrafficSource {
		r.Evidence = append(r.Evidence, "no traffic source is configured, so a traffic surge was not checked (add sources.prometheus to check it)")
	}
	return r
}

// withLogsOnly caps a verdict from error classes at medium when the errors
// come from logs only (ADR-0024). Client spans are what shows that a call to
// someone else failed, or that none did; without them the shares look purer
// than they are. A traffic surge does not rest on the errors, so it keeps its
// own confidence.
func withLogsOnly(r Result, in Input) Result {
	if !in.NoClientSpans || r.Cause == CauseTraffic || r.Confidence != ConfidenceHigh {
		return r
	}
	r.Confidence = ConfidenceMedium
	r.Evidence = append(r.Evidence,
		"the errors were read from logs only, with no client spans to show who was called, so confidence is at most medium")
	return r
}

// providerNotRuledOut reports whether too many of the code errors could be a
// provider's to blame a change for them: without client spans (ADR-0024), the
// others alone must still hold the dominance share.
func providerNotRuledOut(in Input, code ClassShare, cfg Config) bool {
	if !in.NoClientSpans || in.Errors.MaybeProvider == 0 {
		return false
	}
	ours := code.Count - in.Errors.MaybeProvider
	return ours < cfg.MinErrorSamples || float64(ours)/float64(in.Errors.Total)+shareEpsilon < cfg.DominanceShare
}

func decide(in Input, candidates []correlate.Candidate, classes []ClassShare, cfg Config) Result {
	// 1. Traffic surge: confirmed spike with unchanged error mix (S6).
	// Checked before error classes so steady background errors scaled up by
	// traffic do not mask the surge, while new failure modes (S4 rate limits)
	// fail ErrorMixStable and fall through to the external class rules below.
	// The error rate must also stay near baseline: a retry storm after a bad
	// deploy raises traffic and errors together while keeping the same mix.
	// The spiking services must also carry most of the added requests
	// (ADR-0019): a spike on one downstream service while every service grew
	// a little is a low baseline, not a surge.
	if in.Traffic != nil && in.Traffic.IsSpike && errorMixStable(in, cfg.MixTolerance) &&
		errorRatesSteady(in, cfg.SurgeMaxErrorRateIncrease) && surgeCarriesGrowth(in, cfg.SurgeMinAddedShare) {
		return decideTrafficSurge(in, candidates, classes, cfg)
	}

	// 2. Dominant error class (requires at least MinErrorSamples of that
	// class: errors of other classes are not evidence for it).
	if len(classes) > 0 && classes[0].Count >= cfg.MinErrorSamples && classes[0].Share+shareEpsilon >= cfg.DominanceShare {
		top := classes[0]
		if cause, external := externalCause(top.Class); external {
			return decideExternalClass(in, top, cause, candidates, classes, cfg)
		}
		if top.Class == fingerprint.ClassCode {
			return decideCodeClass(in, top, candidates, classes, cfg)
		}
	}

	// 3. Otherwise: evidence is missing, too thin, or split (S8).
	return decideUnknown(in, candidates, classes, cfg)
}

func decideTrafficSurge(in Input, candidates []correlate.Candidate, classes []ClassShare, cfg Config) Result {
	conf := ConfidenceMedium
	// A recent-window baseline ignores time of day, so it never gives high.
	if in.Traffic.Factor >= cfg.HighConfidenceTrafficFactor && !in.Traffic.RecentBaseline {
		conf = ConfidenceHigh
	}
	var ev []string
	if in.Traffic.Reason != "" {
		ev = append(ev, in.Traffic.Reason)
	} else {
		ev = append(ev, fmt.Sprintf("traffic %.1fx baseline (%d vs %d expected)",
			in.Traffic.Factor, in.Traffic.WindowRequests, in.Traffic.ExpectedRequests))
	}
	switch {
	case in.Errors.Total == 0:
		ev = append(ev, "no new error classes appeared during the surge")
	case in.BaselineScale > 0:
		ev = append(ev, fmt.Sprintf("no error class rose above its baseline rate while gaining more than %s of the mix, across %d error sample(s)",
			sharePoints(cfg.MixTolerance), in.Errors.Total))
	default:
		ev = append(ev, fmt.Sprintf("error mix stayed within %s of baseline across %d error sample(s)",
			sharePoints(cfg.MixTolerance), in.Errors.Total))
	}
	if line := surgeShareLine(in); line != "" {
		ev = append(ev, line)
	}
	ev = append(ev, fmt.Sprintf("error rate %.1f%% vs %.1f%% at baseline",
		in.Traffic.WindowErrorRate*100, in.Traffic.BaselineErrorRate*100))
	if len(candidates) > 0 && candidates[0].Score+shareEpsilon >= cfg.MinChangeScore {
		ev = append(ev, notBlamedChangeLine(candidates[0], "traffic surged with an unchanged error mix"))
	}
	return Result{
		Side:       SideExternal,
		Cause:      CauseTraffic,
		Confidence: conf,
		Evidence:   ev,
		Candidates: topN(candidates, maxCandidates),
		TopClasses: classes,
	}
}

func decideExternalClass(
	in Input,
	top ClassShare,
	cause Cause,
	candidates []correlate.Candidate,
	classes []ClassShare,
	cfg Config,
) Result {
	conf := ConfidenceMedium
	// The sample floor counts the class's own errors: errors of other
	// classes are not evidence for this one, so they must not lift it to high.
	if top.Share+shareEpsilon >= cfg.HighConfidenceShare && top.Count >= cfg.HighConfidenceSamples {
		conf = ConfidenceHigh
	}
	hasChange := len(candidates) > 0 && candidates[0].Score+shareEpsilon >= cfg.MinChangeScore

	ev := []string{
		fmt.Sprintf("%s of errors (%d/%d) classified as %s", pct(top.Share), top.Count, in.Errors.Total, top.Class),
	}

	// AccessDenied is account class, but it nearly always follows a change on
	// our side (an IAM policy, a role, a rotated key) rather than the provider
	// closing our account. With a plausible change, blame it; without one,
	// stay external but do not claim high confidence.
	if top.Class == fingerprint.ClassAccount && mostlyAccessDenied(in.Errors.Groups) {
		notBlamed := ""
		if failed, ok := likelyFailedDeploy(in, cfg); ok && outranked(candidates, failed) {
			notBlamed = outrankedLine
		} else if hasChange && surgeUnconfirmed(in, cfg) {
			notBlamed = unconfirmedSurgeLine
		} else if hasChange {
			notBlamed = surgeNotRuledOut(in, top, candidates[0].Change, cfg)
		}
		if notBlamed != "" {
			return Result{
				Side:       SideUnknown,
				Confidence: ConfidenceLow,
				Evidence: append(ev,
					"most account errors are AccessDenied, which usually follows a change to our own permissions", notBlamed),
				Candidates: topN(candidates, maxCandidates),
				TopClasses: classes,
			}
		}
		if hasChange {
			best := candidates[0]
			ev = append(ev,
				"most account errors are AccessDenied, which usually follows a change to our own permissions",
				formatChangeEvidence(best))
			return Result{
				Side:       SideOurSide,
				Cause:      CauseChange,
				Confidence: ConfidenceMedium,
				Evidence:   ev,
				Change:     &best,
				Candidates: topN(candidates, maxCandidates),
				TopClasses: classes,
			}
		}
		conf = ConfidenceMedium
		ev = append(ev, "most account errors are AccessDenied, which can also mean our own permissions changed outside the recorded changes")
	}
	if g, ok := topGroupForClass(in.Errors.Groups, top.Class); ok {
		ev = append(ev, formatGroupEvidence(g))
	}
	if in.Traffic != nil && in.Traffic.IsSpike && in.Traffic.Reason != "" {
		ev = append(ev, "traffic also spiked: "+in.Traffic.Reason)
	}
	if hasChange {
		ev = append(ev, notBlamedChangeLine(candidates[0],
			fmt.Sprintf("%s of errors are %s failures", pct(top.Share), top.Class)))
	} else if len(candidates) == 0 && !in.Missing.Changes {
		ev = append(ev, noCandidateLine(in, "no changes recorded in the lookback window"))
	}

	return Result{
		Side:       SideExternal,
		Cause:      cause,
		Confidence: conf,
		Evidence:   ev,
		Candidates: topN(candidates, maxCandidates),
		TopClasses: classes,
	}
}

func decideCodeClass(
	in Input,
	top ClassShare,
	candidates []correlate.Candidate,
	classes []ClassShare,
	cfg Config,
) Result {
	ev := []string{
		fmt.Sprintf("%s of errors (%d/%d) classified as code", pct(top.Share), top.Count, in.Errors.Total),
	}
	if g, ok := topGroupForClass(in.Errors.Groups, fingerprint.ClassCode); ok {
		ev = append(ev, formatGroupEvidence(g))
	}

	failed, failedLikely := likelyFailedDeploy(in, cfg)
	blocked := failedLikely && outranked(candidates, failed)
	hasChange := len(candidates) > 0 && candidates[0].Score+shareEpsilon >= cfg.MinChangeScore
	unconfirmed := hasChange && surgeUnconfirmed(in, cfg)
	notRuledOut := providerNotRuledOut(in, top, cfg)
	surgeLine := ""
	if hasChange {
		surgeLine = surgeNotRuledOut(in, top, candidates[0].Change, cfg)
	}
	if hasChange && !blocked && !unconfirmed && !notRuledOut && surgeLine == "" {
		best := candidates[0]
		conf := ConfidenceMedium
		if top.Share+shareEpsilon >= cfg.HighConfidenceShare &&
			top.Count >= cfg.HighConfidenceSamples &&
			best.Score+shareEpsilon >= cfg.HighConfidenceChangeScore {
			conf = ConfidenceHigh
		}
		ev = append(ev, formatChangeEvidence(best))
		// ADR-0016 rule 7: a change that is a candidate only because the
		// incident start moved later is at most medium.
		if in.Start.movedChange(best) {
			conf = ConfidenceMedium
			ev = append(ev, fmt.Sprintf("change %q is a candidate only because the incident start moved later (ADR-0016), so confidence is at most medium",
				best.Change.Title))
		}
		if failedLikely && conf == ConfidenceHigh {
			conf = ConfidenceMedium
			ev = append(ev, "a failed deployment could also explain the errors, so confidence is at most medium")
		}
		return Result{
			Side:       SideOurSide,
			Cause:      CauseChange,
			Confidence: conf,
			Evidence:   ev,
			Change:     &best,
			Candidates: topN(candidates, maxCandidates),
			TopClasses: classes,
		}
	}

	switch {
	case blocked:
		ev = append(ev, outrankedLine)
	case unconfirmed:
		ev = append(ev, unconfirmedSurgeLine)
	case surgeLine != "":
		ev = append(ev, surgeLine)
	case len(candidates) == 0 && in.Missing.Changes:
		ev = append(ev, "no readable change to attribute the code errors to")
	case len(candidates) == 0:
		ev = append(ev, noCandidateLine(in, "no changes in the lookback window to attribute the code errors to"))
	case !hasChange:
		ev = append(ev, fmt.Sprintf("best change candidate %q scored %.2f, below the %.2f threshold",
			candidates[0].Change.Title, candidates[0].Score, cfg.MinChangeScore))
	}
	// The surge rule leaves these errors out too, so its line needs this one.
	if notRuledOut || surgeLine != "" && in.NoClientSpans && in.Errors.MaybeProvider > 0 {
		ev = append(ev, fmt.Sprintf("%d of %d errors could be a provider's: they come from logs that do not say whose failure it was, "+
			"so no change is blamed (to settle it, log the error's words and the host of each failed call, or name the field that holds the host in sources.loki.peer_field)",
			in.Errors.MaybeProvider, in.Errors.Total))
	}
	return Result{
		Side:       SideUnknown,
		Confidence: ConfidenceLow,
		Evidence:   ev,
		Candidates: topN(candidates, maxCandidates),
		TopClasses: classes,
	}
}

func decideUnknown(in Input, candidates []correlate.Candidate, classes []ClassShare, cfg Config) Result {
	var ev []string
	switch {
	case in.Errors.Total == 0:
		ev = append(ev, "no error samples observed in the window")
		if in.Traffic != nil && in.Traffic.Reason != "" {
			ev = append(ev, in.Traffic.Reason)
		}
	case in.Errors.Total < cfg.MinErrorSamples:
		ev = append(ev, fmt.Sprintf("only %d error sample(s) observed (need at least %d to decide)",
			in.Errors.Total, cfg.MinErrorSamples))
	case len(classes) > 0 && classes[0].Share+shareEpsilon >= cfg.DominanceShare && classes[0].Count < cfg.MinErrorSamples:
		ev = append(ev, fmt.Sprintf("only %d %s error sample(s) observed (need at least %d of one class to decide)",
			classes[0].Count, classes[0].Class, cfg.MinErrorSamples))
	case len(classes) > 0:
		parts := make([]string, 0, min(len(classes), 3))
		for _, c := range classes[:min(len(classes), 3)] {
			parts = append(parts, fmt.Sprintf("%s %s", c.Class, pct(c.Share)))
		}
		ev = append(ev, fmt.Sprintf("no error class reached %s (%s across %d samples)",
			pct(cfg.DominanceShare), strings.Join(parts, ", "), in.Errors.Total))
	}

	ev = append(ev, candidateLine(in, candidates)...)

	return Result{
		Side:       SideUnknown,
		Confidence: ConfidenceLow,
		Evidence:   ev,
		Candidates: topN(candidates, maxCandidates),
		TopClasses: classes,
	}
}

// decideMissingErrors returns UNKNOWN when the window's error samples could
// not be fully read. Partial counts are shown for a human, never decided on.
func decideMissingErrors(in Input, candidates []correlate.Candidate, classes []ClassShare) Result {
	ev := []string{"error samples could not be read completely, so no verdict is given"}
	if len(classes) > 0 {
		ev = append(ev, fmt.Sprintf("partial data only: %s of %d readable error sample(s) classified as %s",
			pct(classes[0].Share), in.Errors.Total, classes[0].Class))
	}
	if in.Traffic != nil && in.Traffic.Reason != "" {
		ev = append(ev, in.Traffic.Reason)
	}
	ev = append(ev, candidateLine(in, candidates)...)
	ev = append(ev, in.Missing.evidence(in.NoErrorSource)...)
	return Result{
		Side:       SideUnknown,
		Confidence: ConfidenceLow,
		Evidence:   ev,
		Candidates: topN(candidates, maxCandidates),
		TopClasses: classes,
	}
}

// decideWithoutErrorSource decides when no source can return error samples.
// A surge needs only traffic: request counts far above baseline with the 5xx
// rate steady. Every other verdict needs to know what the errors were, so it
// is UNKNOWN. Changes are listed but never blamed: a 5xx rise alone cannot
// tell our bug from a provider failure our code reports as 5xx.
func decideWithoutErrorSource(in Input, candidates []correlate.Candidate, cfg Config) Result {
	const noSource = "no error source is configured: the traffic source counts errors but does not say what they were, " +
		"so wasitus cannot tell our failures from a provider's (add sources.signoz or sources.loki to classify errors)"
	t := in.Traffic
	// The surge share applies here as in rule 1 (ADR-0019): it reads only
	// traffic.
	if t != nil && t.IsSpike && errorRatesSteady(in, cfg.SurgeMaxErrorRateIncrease) && surgeCarriesGrowth(in, cfg.SurgeMinAddedShare) {
		ev := []string{
			t.Reason,
			fmt.Sprintf("error rate %.1f%% vs %.1f%% at baseline", t.WindowErrorRate*100, t.BaselineErrorRate*100),
			"no error source is configured, so the mix of errors could not be checked",
		}
		if line := surgeShareLine(in); line != "" {
			ev = append(ev, line)
		}
		if len(candidates) > 0 && candidates[0].Score+shareEpsilon >= cfg.MinChangeScore {
			ev = append(ev, notBlamedChangeLine(candidates[0], "traffic surged with a steady error rate"))
		}
		return Result{
			Side:       SideExternal,
			Cause:      CauseTraffic,
			Confidence: ConfidenceMedium,
			Evidence:   ev,
			Candidates: topN(candidates, maxCandidates),
		}
	}

	// Errors rose on some service, compared with a baseline that was read: a
	// missing baseline is unknown, not 0%.
	roseSvc, rose, errorsRose := risingErrors(in, statusPageErrorRise)

	// Errors rose while a listed certificate or credential is expired right
	// now, in a window that reaches now (ADR-0014 rule 3; a domain
	// registration never decides). More specific than a status page, so it
	// comes first; still low, because the errors were not read.
	if errorsRose && in.WindowReachesNow {
		for _, e := range in.Expiries {
			if e.ExpiredNow && e.Kind != "domain" {
				return Result{
					Side:       SideExternal,
					Cause:      CauseExpiry,
					Confidence: ConfidenceLow,
					Evidence: []string{
						errorRateLine(roseSvc, rose),
						fmt.Sprintf("%s %s is expired now, while errors rose; with no error source configured, this rests on the expiry check, not on what the errors said",
							e.Kind, e.Subject),
					},
					Candidates: topN(candidates, maxCandidates),
				}
			}
		}
	}

	// Errors rose as one provider's probe started failing
	// (ADR-0015 rule 4). After expiry, because an HTTPS probe also fails on
	// an expired certificate; before the status page, which then only adds
	// evidence.
	if r, ok := decideFromProbes(in, candidates, cfg); ok {
		return r
	}

	// Errors rose sharply while a provider declared a major incident: the one
	// case a status page decides (ADR-0013), at low confidence, because the
	// errors themselves cannot be classified. withIncidents names the incident.
	if inc, ok := majorIncident(in); ok && errorsRose {
		return Result{
			Side:       SideExternal,
			Cause:      CauseDependency,
			Confidence: ConfidenceLow,
			Evidence: []string{
				errorRateLine(roseSvc, rose),
				fmt.Sprintf("%s declared a %s incident while errors rose; with no error source configured, this rests on the provider's own report, not on what the errors said",
					inc.Provider, inc.Impact),
			},
			Candidates: topN(candidates, maxCandidates),
		}
	}

	ev := []string{noSource}
	if t != nil {
		if t.Reason != "" {
			ev = append(ev, t.Reason)
		}
		if t.WindowBuckets > 0 {
			ev = append(ev, fmt.Sprintf("error rate %.1f%% vs %.1f%% at baseline", t.WindowErrorRate*100, t.BaselineErrorRate*100))
		}
	}
	ev = append(ev, candidateLine(in, candidates)...)
	return Result{
		Side:       SideUnknown,
		Confidence: ConfidenceLow,
		Evidence:   ev,
		Candidates: topN(candidates, maxCandidates),
	}
}

// candidateLine names the top change candidate, or says there were none when
// every change source was read.
func candidateLine(in Input, candidates []correlate.Candidate) []string {
	switch {
	case len(candidates) > 0:
		return []string{fmt.Sprintf("top change candidate: %s (score %.2f)",
			candidates[0].Change.Title, candidates[0].Score)}
	case in.Missing.Changes:
		return nil // Missing.evidence says the change source failed
	default:
		return []string{noCandidateLine(in, "no changes recorded in the lookback window")}
	}
}

// noCandidateLine explains an empty candidate list: none (no change in the
// lookback window before the first symptom), plus any changes left out
// because they came after it. It states the rule, not that a late change
// could not have caused the incident: when errors that were already there
// set the first symptom, a late change may well be the real cause.
func noCandidateLine(in Input, none string) string {
	if in.NotLiveChanges > 0 || len(in.FailedDeploys) > 0 {
		// withOmittedChanges names those.
		none = strings.Replace(none, "no changes", "no other changes", 1)
	}
	if in.LateChanges <= 0 {
		return none
	}
	what := "1 change after it is"
	if in.LateChanges > 1 {
		what = fmt.Sprintf("%d changes after it are", in.LateChanges)
	}
	return fmt.Sprintf("%s (first symptom at %s UTC); %s not considered as a cause",
		none, in.FirstSymptom.UTC().Format("2006-01-02 15:04"), what)
}

func errorMixStable(in Input, tolerance float64) bool {
	winCounts := make(map[string]int, len(in.Errors.Groups))
	for _, g := range in.Errors.Groups {
		if g.Count > 0 {
			winCounts[string(g.Class)] += g.Count
		}
	}
	if len(winCounts) == 0 && in.Errors.Total > 0 {
		for class, share := range in.Errors.Shares {
			if n := int(math.Round(share * float64(in.Errors.Total))); n > 0 {
				winCounts[string(class)] = n
			}
		}
	}
	baseCounts := make(map[string]int, len(in.BaselineErrors))
	for class, n := range in.BaselineErrors {
		if n > 0 {
			baseCounts[string(class)] = n
		}
	}
	if in.BaselineScale > 0 {
		return traffic.ErrorMixStableGrowth(baseCounts, winCounts, tolerance, in.BaselineScale)
	}
	return traffic.ErrorMixStable(baseCounts, winCounts, tolerance)
}

// surgeShare is the share of the window's added requests carried by the
// services that spiked (ADR-0019): added is the sum over in.ServiceTraffic
// of max(0, window - expected). ok is false when there is nothing to
// measure (no per-service results, or no service above its baseline); the
// surge check then passes, as before ADR-0019. Every service counts,
// internal calls included, so a surge that fans out into many downstream
// services each under the spike factor lowers the share. A service without a
// full baseline is left out: its expected count is unknown, not zero, so none
// of its requests can be called added (ADR-0022).
func surgeShare(in Input) (share float64, spiking []string, ok bool) {
	var added, bySpikes int
	for _, svc := range slices.Sorted(maps.Keys(in.ServiceTraffic)) {
		r := in.ServiceTraffic[svc]
		if r.BaselineBuckets < r.WindowBuckets {
			continue
		}
		d := r.WindowRequests - r.ExpectedRequests
		if d <= 0 {
			continue
		}
		added += d
		if r.IsSpike {
			bySpikes += d
			spiking = append(spiking, svc)
		}
	}
	if added == 0 {
		return 0, nil, false
	}
	return float64(bySpikes) / float64(added), spiking, true
}

// surgeShareLine is the evidence line for surgeShare, or "" when there is
// nothing to measure or no service spiked.
func surgeShareLine(in Input) string {
	share, spiking, ok := surgeShare(in)
	if !ok || len(spiking) == 0 {
		return ""
	}
	return fmt.Sprintf("%s carried %.1f%% of the added requests", strings.Join(spiking, ", "), share*100)
}

// surgeCarriesGrowth reports whether the spiking services carry at least
// minShare of the window's added requests (surgeShare).
func surgeCarriesGrowth(in Input, minShare float64) bool {
	share, _, ok := surgeShare(in)
	return !ok || share+shareEpsilon >= minShare
}

// errorRateSteady reports whether the window's error rate rose by no more
// than maxIncrease (absolute) over the baseline's.
func errorRateSteady(t *traffic.Result, maxIncrease float64) bool {
	return t.WindowErrorRate <= t.BaselineErrorRate+maxIncrease+shareEpsilon
}

// minRateRequestsPerBucket is the least traffic, in requests per bucket
// (in the window or expected from the baseline), a service needs before its
// error rate counts. On a near-idle
// service one failed request is a large rate (1 of 9 is 11%), which must not
// block a real surge elsewhere or count as errors rising. It matches the
// floor below which a service's own spike is ignored.
const minRateRequestsPerBucket = 10

// rateComparable reports whether r's error rate can be compared with its
// baseline: both were read, and the service is not near-idle. Volume counts
// from either side: a busy service whose traffic collapses while all of it
// fails (clients giving up on a broken checkout) is the rise to catch, not
// an idle service.
func rateComparable(r traffic.Result) bool {
	volume := max(r.WindowRequests, r.ExpectedRequests)
	return r.WindowBuckets > 0 && r.BaselineBuckets > 0 &&
		volume >= minRateRequestsPerBucket*r.WindowBuckets
}

// errorRatesSteady is errorRateSteady for in.Traffic and every service in
// in.ServiceTraffic whose rate is comparable (rateComparable).
func errorRatesSteady(in Input, maxIncrease float64) bool {
	if in.Traffic != nil && !errorRateSteady(in.Traffic, maxIncrease) {
		return false
	}
	for _, r := range in.ServiceTraffic {
		if rateComparable(r) && !errorRateSteady(&r, maxIncrease) {
			return false
		}
	}
	return true
}

// risingErrors returns the first service (sorted by name; "" for
// in.Traffic) whose error rate rose by at least rise over its baseline. Only
// comparable rates count (rateComparable): a missing baseline is unknown, not
// 0%, and one failure on a near-idle service is not a rise.
func risingErrors(in Input, rise float64) (string, traffic.Result, bool) {
	rose := func(r traffic.Result) bool {
		return rateComparable(r) && r.WindowErrorRate >= r.BaselineErrorRate+rise-shareEpsilon
	}
	for _, svc := range slices.Sorted(maps.Keys(in.ServiceTraffic)) {
		if r := in.ServiceTraffic[svc]; rose(r) {
			return svc, r, true
		}
	}
	if in.Traffic != nil && rose(*in.Traffic) {
		return "", *in.Traffic, true
	}
	return "", traffic.Result{}, false
}

// errorRateLine is the "error rate x% vs y% at baseline" evidence line,
// naming the service when there is one.
func errorRateLine(svc string, r traffic.Result) string {
	line := fmt.Sprintf("error rate %.1f%% vs %.1f%% at baseline", r.WindowErrorRate*100, r.BaselineErrorRate*100)
	if svc != "" {
		line = svc + ": " + line
	}
	return line
}

func externalCause(c fingerprint.Class) (Cause, bool) {
	switch c {
	case fingerprint.ClassDependency:
		return CauseDependency, true
	case fingerprint.ClassAccount:
		return CauseAccount, true
	case fingerprint.ClassLimit:
		return CauseLimit, true
	case fingerprint.ClassExpiry:
		return CauseExpiry, true
	default:
		return CauseNone, false
	}
}

func rankClasses(rep fingerprint.Report) []ClassShare {
	if rep.Total <= 0 {
		return nil
	}
	counts := make(map[fingerprint.Class]int)
	for _, g := range rep.Groups {
		if g.Count > 0 {
			counts[g.Class] += g.Count
		}
	}
	if len(counts) == 0 {
		for class, share := range rep.Shares {
			if share > 0 {
				counts[class] = int(math.Round(share * float64(rep.Total)))
			}
		}
	}
	out := make([]ClassShare, 0, len(counts))
	for class, n := range counts {
		share := rep.Shares[class]
		if share == 0 && n > 0 {
			share = float64(n) / float64(rep.Total)
		}
		out = append(out, ClassShare{Class: class, Share: share, Count: n})
	}
	slices.SortFunc(out, func(a, b ClassShare) int {
		return cmp.Or(
			cmp.Compare(b.Share, a.Share),
			cmp.Compare(b.Count, a.Count),
			cmp.Compare(a.Class, b.Class),
		)
	})
	return out
}

func sortedCandidates(in []correlate.Candidate) []correlate.Candidate {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.SortStableFunc(out, func(a, b correlate.Candidate) int {
		return cmp.Or(
			cmp.Compare(b.Score, a.Score),
			cmp.Compare(a.Before, b.Before),
			cmp.Compare(a.Change.ID, b.Change.ID),
			cmp.Compare(a.Change.Source, b.Change.Source),
		)
	})
	return out
}

func topGroupForClass(groups []fingerprint.Group, class fingerprint.Class) (fingerprint.Group, bool) {
	var best fingerprint.Group
	found := false
	for _, g := range groups {
		if g.Class != class {
			continue
		}
		if !found || g.Count > best.Count ||
			(g.Count == best.Count && cmp.Or(cmp.Compare(g.Service, best.Service), cmp.Compare(g.Signature, best.Signature)) < 0) {
			best, found = g, true
		}
	}
	return best, found
}

// mostlyAccessDenied reports whether at least half of the account-class
// errors are in groups decided by the AccessDenied rule.
func mostlyAccessDenied(groups []fingerprint.Group) bool {
	var denied, account int
	for _, g := range groups {
		if g.Class != fingerprint.ClassAccount {
			continue
		}
		account += g.Count
		if g.RuleID == fingerprint.RuleAccessDenied {
			denied += g.Count
		}
	}
	return account > 0 && 2*denied >= account
}

func formatGroupEvidence(g fingerprint.Group) string {
	svc := g.Service
	if svc == "" {
		svc = "unknown service"
	}
	return fmt.Sprintf("top error group in %s: %s (%d occurrences, rule %s)", svc, g.Signature, g.Count, g.RuleID)
}

func formatChangeEvidence(c correlate.Candidate) string {
	if len(c.Reasons) == 0 {
		return fmt.Sprintf("correlated change: %s (score %.2f)", c.Change.Title, c.Score)
	}
	return fmt.Sprintf("correlated change: %s (score %.2f: %s)", c.Change.Title, c.Score, strings.Join(c.Reasons, "; "))
}

func notBlamedChangeLine(c correlate.Candidate, because string) string {
	return fmt.Sprintf("recent change %q (score %.2f) was not blamed because %s", c.Change.Title, c.Score, because)
}

func topN(in []correlate.Candidate, n int) []correlate.Candidate {
	if len(in) == 0 {
		return nil
	}
	return in[:min(len(in), n)]
}

func pct(v float64) string {
	return fmt.Sprintf("%.0f%%", math.Round(v*100))
}

// sharePoints formats a change in share as percentage points ("15 points"),
// so it is not read as a relative change of 15%.
func sharePoints(v float64) string {
	return fmt.Sprintf("%.0f points", math.Round(v*100))
}
