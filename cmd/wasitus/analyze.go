package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/collector/expiry"
	"github.com/alloteyphil/wasitus/internal/collector/probe"
	"github.com/alloteyphil/wasitus/internal/collector/statuspage"
	"github.com/alloteyphil/wasitus/internal/config"
	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/render"
	"github.com/alloteyphil/wasitus/internal/traffic"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// analysisResult holds the outputs of stages 3–5 (fingerprint, traffic,
// correlate, verdict) for one CLI run.
type analysisResult struct {
	ErrorGroups []render.ErrorGroup
	Verdict     *render.Verdict
	Warnings    []string
	Failures    []error
	// Decision is the verdict with its blamed change, for an evidence
	// bundle; nil when the analysis stopped early.
	Decision *verdict.Result
	// InternalHosts is the final internal-host list the rules used, which a
	// bundle records so a replay needs no config (ADR-0017).
	InternalHosts []string
}

// loadUserRules reads and validates the optional user fingerprint rules file
// upfront so a bad rules file fails fast before any network calls.
func loadUserRules(cfg *config.Config) ([]byte, error) {
	path := cfg.RulesFilePath()
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read rules_file: %w", err)
	}
	if _, err := fingerprint.LoadRules(data, fingerprint.Options{}); err != nil {
		return nil, fmt.Errorf("load rules_file %s: %w", path, err)
	}
	return data, nil
}

// analysisSources are the backends the analysis reads from, one per
// capability (ADR-0012). A nil source is not configured.
type analysisSources struct {
	Errors  collector.ErrorSource
	Traffic collector.TrafficSource
	// Expiry holds the expiry checks' findings (ADR-0014), and Now when they
	// ran, to tell whether the window reaches now. Nil: not configured.
	Expiry expiryFindings
	// Probes holds the probe histories (ADR-0015). Nil: not configured.
	Probes probeHistorySource
	Now    time.Time
}

// expiryFindings is what the analysis reads from the expiry checks after
// collection (*expiry.Collector); a replay implements it from a bundle.
type expiryFindings interface{ Findings() []expiry.Finding }

// probeHistorySource is what the analysis reads from the probes after
// collection (*probe.Collector); a replay implements it from a bundle.
type probeHistorySource interface{ Histories() []probe.History }

// probeHistories turns the probe histories into verdict input.
func probeHistories(c probeHistorySource) []verdict.ProbeHistory {
	if c == nil {
		return nil
	}
	var out []verdict.ProbeHistory
	for _, h := range c.Histories() {
		vh := verdict.ProbeHistory{
			Provider: h.Provider, Target: h.Target.Target, Hosts: h.Hosts,
			First: h.First, Failed: h.Failed, Steps: make([]verdict.ProbeStep, len(h.Steps)),
		}
		for i, s := range h.Steps {
			switch s {
			case probe.StepFail:
				vh.Steps[i] = verdict.ProbeFail
			case probe.StepPass:
				vh.Steps[i] = verdict.ProbePass
			}
		}
		for _, r := range h.Runs {
			vh.Runs = append(vh.Runs, verdict.ProbeRun{Start: r.Start, End: r.End, AlreadyFailing: r.AlreadyFailing})
		}
		out = append(out, vh)
	}
	return out
}

// windowNowSlack is how far before now a window may end and still "reach
// now" for expiry checks: a responder's --to now, a minute or two ago.
const windowNowSlack = 10 * time.Minute

// expiries turns the expiry findings into verdict evidence: those that
// expired inside the window, or before its end and still expired when
// checked, if the window reaches now (ADR-0014).
func expiries(src analysisSources, win event.Window) (out []verdict.Expiry, reachesNow bool) {
	if src.Expiry == nil {
		return nil, false
	}
	reachesNow = !win.To.Before(src.Now.Add(-windowNowSlack))
	for _, f := range src.Expiry.Findings() {
		expiredNow := f.ExpiredAt(f.CheckedAt)
		inWindow := win.Contains(f.Expires)
		stillExpired := expiredNow && reachesNow && f.Expires.Before(win.To)
		if !inWindow && !stillExpired {
			continue
		}
		out = append(out, verdict.Expiry{Kind: string(f.Kind), Subject: f.Subject, Expires: f.Expires, ExpiredNow: expiredNow})
	}
	return out, reachesNow
}

// analyzeIncident runs stages 3–5 (fingerprinting, traffic spike detection,
// change correlation, and verdict) using telemetry from src. Non-fatal query
// failures are returned in Failures so the timeline still renders with
// exitPartial, and each one is passed to the verdict as a missing input so it
// is never read as "nothing found". st says which sources already failed
// during collection and which kinds of source exist; cfg is the part of the
// config the analysis reads. Neither is read from the config file here, so a
// replay can pass recorded ones (ADR-0017).
func analyzeIncident(
	ctx context.Context,
	src analysisSources,
	st runState,
	cfg analysisConfig,
	userRules []byte,
	win event.Window,
	events []event.Event,
) analysisResult {
	var out analysisResult
	collected := st.Collected
	missing := verdict.Missing{Changes: collected.Changes, StatusPages: collected.StatusPages, Expiry: collected.Expiry,
		Probes: collected.Probes, Errors: st.ErrorsFailed, Traffic: st.TrafficFailed}

	var samples []collector.ErrorSample
	if src.Errors != nil {
		var w1 []string
		var err error
		samples, w1, err = src.Errors.ErrorSamples(ctx, win)
		appendPrefixed(&out.Warnings, src.Errors.Name()+": ", w1)
		switch {
		case errors.Is(err, collector.ErrTruncated):
			missing.ErrorsTruncated = true // the source's warnings say so
		case err != nil:
			out.Failures = append(out.Failures, fmt.Errorf("%s: error samples: %w", src.Errors.Name(), err))
			missing.Errors = true
		}
	}

	tcfg := traffic.DefaultConfig()
	trafficWin := alignTrafficWindow(win, tcfg.BucketSize)
	var winBuckets, baseBuckets map[string][]collector.TrafficBucket
	if src.Traffic != nil {
		var w2 []string
		var err error
		winBuckets, w2, err = src.Traffic.TrafficBuckets(ctx, trafficWin, tcfg.BucketSize)
		appendPrefixed(&out.Warnings, src.Traffic.Name()+": ", w2)
		if err != nil {
			out.Failures = append(out.Failures, fmt.Errorf("%s: window traffic: %w", src.Traffic.Name(), err))
			missing.Traffic = true
		} else if len(winBuckets) == 0 {
			// Sources leave out buckets with no data (ADR-0019), so an empty
			// window is lost telemetry or nothing received at all: wasitus
			// cannot tell which, and must not call it quiet.
			out.Warnings = append(out.Warnings, src.Traffic.Name()+
				": no traffic data in the window, so a surge could not be checked (lost telemetry and no requests at all look the same)")
		}
	}

	if len(winBuckets) > 0 {
		// Include one extra bucket before day BaselineDays so traffic.Analyze
		// has the n = -1 neighbor slot on the oldest baseline day.
		baseWin := event.Window{
			From: trafficWin.From.Add(-time.Duration(tcfg.BaselineDays)*24*time.Hour - tcfg.BucketSize),
			To:   trafficWin.From,
		}
		var w3 []string
		var err error
		baseBuckets, w3, err = src.Traffic.TrafficBuckets(ctx, baseWin, tcfg.BucketSize)
		appendPrefixed(&out.Warnings, src.Traffic.Name()+": ", w3)
		if err != nil {
			out.Failures = append(out.Failures, fmt.Errorf("%s: baseline traffic: %w", src.Traffic.Name(), err))
			missing.Traffic = true
		}
	}

	hosts := collectInternalHosts(cfg.InternalHosts, events, samples, winBuckets, baseBuckets)
	out.InternalHosts = hosts
	rs, err := fingerprint.LoadRules(userRules, fingerprint.Options{InternalHosts: hosts})
	if err != nil {
		// userRules was already validated by loadUserRules, so this should not happen.
		out.Failures = append(out.Failures, fmt.Errorf("fingerprint rules: %w", err))
		return out
	}

	fpReport := rs.Group(toFingerprintSamples(samples))
	trafficRes, serviceTraffic := analyzeTraffic(winBuckets, baseBuckets, tcfg, runningUntil(trafficWin, src.Now))

	// The lookback's error samples: always fetched when there are window
	// errors, for the incident start's ongoing test (ADR-0016 rule 1), and on
	// a traffic spike also for the error mix before the window (S6).
	spike := trafficRes != nil && trafficRes.IsSpike
	// With no traffic to compare, the errors before the window also show
	// which kinds are older than a change (ADR-0026).
	unchecked := missing.Traffic || !trafficCompared(serviceTraffic)
	var baselineErrors map[fingerprint.Class]int
	var base *baselineSamples
	if src.Errors != nil && fpReport.Total > 0 && cfg.Lookback > 0 && (spike || unchecked || cfg.Lookback >= minOngoingLookback) {
		lbFrom := win.From.Add(-cfg.Lookback)
		lbTo := win.From.Add(-time.Millisecond)
		if lbTo.After(lbFrom) {
			lbWin := event.Window{From: lbFrom, To: lbTo}
			baseSamples, w4, err := src.Errors.ErrorSamples(ctx, lbWin)
			appendPrefixed(&out.Warnings, src.Errors.Name()+": ", w4)
			// Part of the samples, spread over the lookback, is enough for the
			// ongoing test. The error mix can come out wrong either way: with
			// the most common class undercounted, a real shift can look stable
			// and confirm a surge; and without traffic, an older kind of error
			// can look new. So then the evidence says the errors are partial,
			// and confidence is at most medium.
			truncated := errors.Is(err, collector.ErrTruncated)
			missing.BaselineErrorsTruncated = truncated && (spike || unchecked)
			if err != nil && !truncated {
				out.Failures = append(out.Failures, fmt.Errorf("%s: baseline errors: %w", src.Errors.Name(), err))
				// Only the surge check reads the error mix, so only then is
				// it a missing verdict input; the start just skips the
				// ongoing test (rule 5).
				missing.BaselineErrors = spike
				out.Warnings = append(out.Warnings,
					"the errors before the window could not be read, so errors already happening were not left out of the incident start")
			}
			// Exclude anything at or after win.From so window errors never leak into
			// baseline. The mix is not taken from a failed read: what was read can
			// come from any part of the lookback, and could confirm a surge.
			filtered := filterBefore(baseSamples, win.From)
			base = &baselineSamples{From: lbFrom, Samples: toFingerprintSamples(filtered), Missing: err != nil && !truncated}
			if spike && !base.Missing && len(filtered) > 0 {
				baselineErrors = classCounts(rs, filtered)
			}
		}
	}

	sm := newStartModel(events, fpReport, toFingerprintSamples(samples), base, win)
	candidates := rankChanges(events, sm, cfg.Lookback)
	expired, reachesNow := expiries(src, win)
	in := verdict.Input{
		Expiries:          expired,
		WindowReachesNow:  reachesNow,
		Errors:            fpReport,
		Candidates:        candidates,
		Traffic:           trafficRes,
		ServiceTraffic:    serviceTraffic,
		BaselineErrors:    baselineErrors,
		BaselineScale:     baselineScale(win, cfg.Lookback, src.Now),
		NoErrorSource:     src.Errors == nil && !st.ErrorsFailed,
		NoTrafficSource:   src.Traffic == nil && !st.TrafficFailed,
		NoChangeSource:    st.NoChangeSource,
		SurgeUnchecked:    errorHistory(unchecked, base, win),
		NoClientSpans:     st.NoClientSpans,
		LateChanges:       lateChanges(events, sm),
		FailedDeploys:     rankFailedDeploys(events, sm, cfg.Lookback),
		NotLiveChanges:    notLiveChanges(events, sm, cfg.Lookback),
		ProviderIncidents: providerIncidents(events, sm.Start, win),
		Probes:            probeHistories(src.Probes),
		FirstSymptom:      sm.Start,
		Start:             startEvidence(events, sm),
		WindowEnd:         win.To,
		TrafficBucket:     tcfg.BucketSize,
		Missing:           missing,
	}
	if len(in.Probes) > 0 {
		in.RiseCandidates = rankChangesAgainstRise(events, in, cfg.Lookback)
	}
	v := verdict.Decide(in, verdict.DefaultConfig())

	out.ErrorGroups = toRenderErrorGroups(fpReport.Groups)
	out.Verdict = toRenderVerdict(v)
	out.Decision = &v
	return out
}

// incidentLead is how long before the first symptom a provider incident may
// start and still count: status pages are written by people during an
// outage, so their times can lag or lead ours (ADR-0013).
const incidentLead = 15 * time.Minute

// providerIncidents turns status-page events into verdict evidence: those
// marked relevant (impact above none, on a listed component) that overlap
// the time from incidentLead before the incident start to the window's end.
func providerIncidents(events []event.Event, start time.Time, win event.Window) []verdict.ProviderIncident {
	from := start.Add(-incidentLead)
	var out []verdict.ProviderIncident
	for _, e := range events {
		if e.Source != statuspage.Source || e.Attrs[statuspage.AttrRelevant] != "true" {
			continue
		}
		if e.Time.After(win.To) || (e.End != nil && e.End.Before(from)) {
			continue
		}
		var hosts []string
		if h := e.Attrs[statuspage.AttrHosts]; h != "" {
			hosts = strings.Split(h, ",")
		}
		out = append(out, verdict.ProviderIncident{
			Provider: e.Attrs[statuspage.AttrProvider],
			Name:     e.Attrs[statuspage.AttrIncident],
			Impact:   e.Attrs[statuspage.AttrImpact],
			Start:    e.Time,
			Hosts:    hosts,
		})
	}
	return out
}

// rankChangesAgainstRise ranks changes against the end of the rise bucket
// (verdict.RiseEnd) for each service whose errors rose, keeping each
// change's best score (ADR-0015 rule 4). Without an alert the first symptom
// is the window start, so rankChanges never sees a deploy made just before
// the rise; and the rise is only known to a bucket, so a deploy inside the
// rise bucket may have caused it too. Failed deployments count: any change
// near the rise keeps rule 4 at low. Nil when there is no rise.
func rankChangesAgainstRise(events []event.Event, in verdict.Input, lookback time.Duration) []correlate.Candidate {
	rise, services, ok := verdict.RiseEnd(in)
	if !ok {
		return nil
	}
	w := correlate.DefaultWeights()
	if lookback > 0 {
		w.Lookback = lookback
	}
	type changeKey struct{ id, source string }
	best := make(map[changeKey]correlate.Candidate)
	for _, svc := range services {
		sym := correlate.Symptom{Start: rise, Service: svc}
		for _, cand := range slices.Concat(correlate.Rank(sym, events, w), correlate.RankFailed(sym, events, w)) {
			k := changeKey{id: cand.Change.ID, source: cand.Change.Source}
			if prev, ok := best[k]; !ok || cand.Score > prev.Score {
				best[k] = cand
			}
		}
	}
	out := slices.Collect(maps.Values(best))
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

// collectInternalHosts gathers the names of our own services so outbound calls
// between internal services stay classified as ClassCode rather than third-party
// dependencies. External dependencies (like mockpay) never emit telemetry to our
// own backends or appear in cfg.Services. configured are the hosts the config
// names as ours (analysisConfig.InternalHosts), already checked, so unlike
// event data they may name a whole domain (".corp.example").
func collectInternalHosts(
	configured []string,
	events []event.Event,
	samples []collector.ErrorSample,
	winBuckets, baseBuckets map[string][]collector.TrafficBucket,
) []string {
	seen := map[string]bool{
		"localhost": true,
		"127.0.0.1": true,
	}
	add := func(s string) {
		s = strings.TrimSpace(s)
		// Reject empty names and leading-dot domain wildcards from untrusted event data.
		if s == "" || strings.HasPrefix(s, ".") {
			return
		}
		seen[s] = true
	}
	for _, h := range configured {
		seen[h] = true
	}
	for _, e := range events {
		if e.Kind == event.KindExternal {
			continue
		}
		add(e.Service)
	}
	for _, s := range samples {
		add(s.Service)
	}
	for svc := range winBuckets {
		add(svc)
	}
	for svc := range baseBuckets {
		add(svc)
	}
	return slices.Sorted(maps.Keys(seen))
}

func filterBefore(in []collector.ErrorSample, cutoff time.Time) []collector.ErrorSample {
	if len(in) == 0 {
		return nil
	}
	out := make([]collector.ErrorSample, 0, len(in))
	for _, s := range in {
		if s.Time.Before(cutoff) {
			out = append(out, s)
		}
	}
	return out
}

// alignTrafficWindow snaps w to whole step-wide UTC boundaries: the start
// down, the end up, so the bucket still running at w.To is included. Rounding
// the end down hid up to a whole bucket: with --to now, an incident that began
// in the current bucket was invisible to the traffic check. The running
// bucket's expected count is scaled by analyzeTraffic (traffic.AnalyzeUntil),
// so it does not dilute Factor; see runningUntil.
func alignTrafficWindow(w event.Window, step time.Duration) event.Window {
	from := w.From.UTC().Truncate(step)
	to := w.To.UTC().Truncate(step)
	if to.Before(w.To.UTC()) {
		to = to.Add(step)
	}
	if !to.After(from) {
		to = from.Add(step)
	}
	return event.Window{From: from, To: to}
}

// runningUntil returns how far the last bucket of the aligned traffic window
// tw has run: now, when now falls inside tw (a --to now investigation), else
// zero. traffic.AnalyzeUntil scales only when that time falls inside the last
// bucket it received, so a now in an earlier bucket scales nothing. A past window's last bucket is finished, so the
// source returns all of it even when the incident window ends partway
// through; scaling its expected count by the window's end then made flat
// traffic look like a surge (found by a bug hunt, 1 Dec 2026).
// baselineScale is the part of the window that has happened over the
// lookback (ADR-0019): baseline error counts times it are what the window
// would hold at the lookback's rate. A window that reaches past now counts
// only up to now. 0 (no lookback, or nothing of the window yet) keeps the
// shares-only mix check.
func baselineScale(win event.Window, lookback time.Duration, now time.Time) float64 {
	end := win.To
	if !now.IsZero() && now.Before(end) {
		end = now
	}
	if lookback <= 0 || !end.After(win.From) {
		return 0
	}
	return float64(end.Sub(win.From)) / float64(lookback)
}

func runningUntil(tw event.Window, now time.Time) time.Time {
	if now.IsZero() || !now.Before(tw.To) || !now.After(tw.From) {
		return time.Time{}
	}
	return now
}

func toFingerprintSamples(in []collector.ErrorSample) []fingerprint.Sample {
	if len(in) == 0 {
		return nil
	}
	out := make([]fingerprint.Sample, len(in))
	for i, s := range in {
		out[i] = fingerprint.Sample{
			Time:          s.Time,
			Service:       s.Service,
			Outbound:      s.Outbound,
			HTTPStatus:    s.HTTPStatus,
			ServerAddress: s.ServerAddress,
			Peer:          s.Peer,
			ExceptionType: s.ExceptionType,
			Message:       s.Message,
			Attrs:         s.Attrs,
		}
	}
	return out
}

// classCounts counts samples per class. It groups them rather than
// classifying one at a time, so relayed evidence is corroborated the same way
// as in the incident window.
func classCounts(rs *fingerprint.RuleSet, samples []collector.ErrorSample) map[fingerprint.Class]int {
	counts := make(map[fingerprint.Class]int)
	for _, g := range rs.Group(toFingerprintSamples(samples)).Groups {
		counts[g.Class] += g.Count
	}
	return counts
}

// minSpikeExpectedPerBucket is the least baseline traffic, in requests per
// bucket, a service needs before its spike can count as a surge.
const minSpikeExpectedPerBucket = 10

// trafficCompared reports whether some service's requests were compared with
// earlier ones, so that a surge could have been seen.
func trafficCompared(services map[string]traffic.Result) bool {
	for _, r := range services {
		if r.WindowBuckets > 0 && r.BaselineBuckets > 0 {
			return true
		}
	}
	return false
}

// errorHistory is verdict.Input.SurgeUnchecked: nil when a surge was checked.
// base is nil when the lookback was not read, because there is none or the
// window has no errors.
func errorHistory(unchecked bool, base *baselineSamples, win event.Window) *verdict.ErrorHistory {
	switch {
	case !unchecked:
		return nil
	case base == nil:
		return &verdict.ErrorHistory{From: win.From}
	}
	h := &verdict.ErrorHistory{From: base.From, First: make(map[verdict.ErrorKind]time.Time), Unread: base.Missing}
	for _, s := range base.Samples {
		k := verdict.ErrorKind{Service: s.Service, Signature: fingerprint.Signature(s)}
		if first, ok := h.First[k]; !ok || s.Time.Before(first) {
			h.First[k] = s.Time
		}
	}
	return h
}

// analyzeTraffic runs traffic.Analyze per service (so a spike on one entry
// service is not diluted by quiet services) and returns the strongest spike,
// or the highest-factor non-spike result when traffic was observed, plus
// every service's own result: a surge on one service must not hide errors
// rising on another (verdict.Input.ServiceTraffic).
func analyzeTraffic(
	winBuckets, baseBuckets map[string][]collector.TrafficBucket,
	cfg traffic.Config,
	end time.Time, // how far a still-running last bucket has run (runningUntil); zero: finished
) (*traffic.Result, map[string]traffic.Result) {
	if len(winBuckets) == 0 {
		return nil, nil
	}
	services := slices.Sorted(maps.Keys(winBuckets))

	var bestSpike *traffic.Result
	var bestSpikeSvc string
	var bestAny *traffic.Result
	perService := make(map[string]traffic.Result, len(services))

	for _, svc := range services {
		res := traffic.AnalyzeUntil(toTrafficBuckets(winBuckets[svc]), toTrafficBuckets(baseBuckets[svc]), cfg, end)
		if res.IsSpike && res.ExpectedRequests < minSpikeExpectedPerBucket*res.WindowBuckets {
			// A near-idle service (say 6 requests against 0 expected) gives a
			// large factor from tiny numbers; it is not a surge.
			res.IsSpike = false
			res.Reason = fmt.Sprintf("%s (ignored: under %d expected requests per bucket)", res.Reason, minSpikeExpectedPerBucket)
		}
		perService[svc] = res
		if res.IsSpike {
			if bestSpike == nil || res.Factor > bestSpike.Factor {
				cp := res
				bestSpike = &cp
				bestSpikeSvc = svc
			}
		}
		if bestAny == nil || res.Factor > bestAny.Factor {
			cp := res
			bestAny = &cp
		}
	}

	if bestSpike != nil {
		if len(services) > 1 && bestSpikeSvc != "" {
			bestSpike.Reason = bestSpikeSvc + ": " + bestSpike.Reason
		}
		return bestSpike, perService
	}
	return bestAny, perService
}

func toTrafficBuckets(in []collector.TrafficBucket) []traffic.Bucket {
	if len(in) == 0 {
		return nil
	}
	out := make([]traffic.Bucket, len(in))
	for i, b := range in {
		out[i] = traffic.Bucket{
			Start:    b.Start,
			Requests: b.Requests,
			Errors:   b.Errors,
		}
	}
	return out
}

// rankChanges ranks changes against each failing service's earliest symptom
// (sm.Targets), keeping each change's highest score so upstream error
// propagation does not hide a same-service deploy. Changes after sm.Start
// are left out.
func rankChanges(events []event.Event, sm startModel, lookback time.Duration) []correlate.Candidate {
	return rankWith(correlate.Rank, events, sm, lookback)
}

// rankFailedDeploys is rankChanges for the failed production deployments
// (ADR-0022), which are never candidates.
func rankFailedDeploys(events []event.Event, sm startModel, lookback time.Duration) []correlate.Candidate {
	return rankWith(correlate.RankFailed, events, sm, lookback)
}

type rankFunc func(correlate.Symptom, []event.Event, correlate.Weights) []correlate.Candidate

func rankWith(rank rankFunc, events []event.Event, sm startModel, lookback time.Duration) []correlate.Candidate {
	w := correlate.DefaultWeights()
	if lookback > 0 {
		w.Lookback = lookback
	}

	targets := sm.Targets
	// A change made after the incident had already started (a responder's
	// rollback or hotfix) cannot have caused it, even if it came before a
	// later cascaded symptom in another service.
	events = slices.DeleteFunc(slices.Clone(events), func(e event.Event) bool {
		return isLateChange(e, sm.Start)
	})

	type changeKey struct {
		id     string
		source string
	}
	best := make(map[changeKey]correlate.Candidate)
	for _, sym := range targets {
		for _, cand := range rank(sym, events, w) {
			k := changeKey{id: cand.Change.ID, source: cand.Change.Source}
			if prev, ok := best[k]; !ok || cand.Score > prev.Score ||
				(cand.Score == prev.Score && cand.Before < prev.Before) {
				best[k] = cand
			}
		}
	}
	if len(best) == 0 {
		return nil
	}
	out := make([]correlate.Candidate, 0, len(best))
	for _, c := range best {
		out = append(out, c)
	}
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

// isLateChange reports whether e is a change made after the incident began.
func isLateChange(e event.Event, start time.Time) bool {
	return e.Kind == event.KindChange && e.Time.After(start)
}

// lateChanges counts the changes rankChanges leaves out because they came
// after the incident began (sm.Start), once per change ID and source as
// rankChanges keys them, so the verdict does not read "no changes" as "none
// at all".
func lateChanges(events []event.Event, sm startModel) int {
	type changeKey struct{ id, source string }
	seen := make(map[changeKey]bool)
	for _, e := range events {
		if isLateChange(e, sm.Start) {
			seen[changeKey{e.ID, e.Source}] = true
		}
	}
	return len(seen)
}

// notLiveChanges counts the changes from the lookback before the incident
// start that never reached production, so they are not candidates (ADR-0022).
func notLiveChanges(events []event.Event, sm startModel, lookback time.Duration) int {
	n := 0
	for _, e := range events {
		if e.Kind == event.KindChange && e.Attrs[correlate.AttrNotLive] != "" &&
			!isLateChange(e, sm.Start) && sm.Start.Sub(e.Time) <= lookback {
			n++
		}
	}
	return n
}

func toRenderErrorGroups(groups []fingerprint.Group) []render.ErrorGroup {
	if len(groups) == 0 {
		return nil
	}
	out := make([]render.ErrorGroup, len(groups))
	for i, g := range groups {
		out[i] = render.ErrorGroup{
			Class:     string(g.Class),
			Service:   g.Service,
			Signature: g.Signature,
			RuleID:    g.RuleID,
			Count:     g.Count,
			Share:     g.Share,
		}
	}
	return out
}

func toRenderVerdict(v verdict.Result) *render.Verdict {
	return &render.Verdict{
		Label:      v.Label(),
		Side:       string(v.Side),
		Cause:      string(v.Cause),
		Confidence: string(v.Confidence),
		Evidence:   v.Evidence,
	}
}

func appendPrefixed(dst *[]string, prefix string, items []string) {
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		*dst = append(*dst, prefix+s)
	}
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
