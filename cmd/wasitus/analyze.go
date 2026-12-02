package main

import (
	"cmp"
	"context"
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
	// ErrorsFailed means an error source is configured but unusable (its
	// collector already failed with bad credentials). The verdict then reads
	// the errors as missing, not as "no error source".
	ErrorsFailed bool
	// Expiry holds the expiry checks' findings (ADR-0014), and Now when they
	// ran, to tell whether the window reaches now. Nil: not configured.
	Expiry *expiry.Collector
	// Probes holds the probe histories (ADR-0015). Nil: not configured.
	Probes *probe.Collector
	Now    time.Time
}

// probeHistories turns the probe histories into verdict input.
func probeHistories(c *probe.Collector) []verdict.ProbeHistory {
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

// any reports whether there is anything to analyse.
func (s analysisSources) any() bool { return s.Errors != nil || s.Traffic != nil || s.ErrorsFailed }

// analyzeIncident runs stages 3–5 (fingerprinting, traffic spike detection,
// change correlation, and verdict) using telemetry from src. Non-fatal query
// failures are returned in Failures so the timeline still renders with
// exitPartial, and each one is passed to the verdict as a missing input so it
// is never read as "nothing found". collected says which sources already
// failed during collection: a change source (GitHub, changes file) or a
// status page.
func analyzeIncident(
	ctx context.Context,
	src analysisSources,
	cfg *config.Config,
	userRules []byte,
	win event.Window,
	events []event.Event,
	collected verdict.Missing,
) analysisResult {
	var out analysisResult
	missing := verdict.Missing{Changes: collected.Changes, StatusPages: collected.StatusPages, Expiry: collected.Expiry,
		Probes: collected.Probes, Errors: src.ErrorsFailed}

	var samples []collector.ErrorSample
	if src.Errors != nil {
		var w1 []string
		var err error
		samples, w1, err = src.Errors.ErrorSamples(ctx, win)
		appendPrefixed(&out.Warnings, src.Errors.Name()+": ", w1)
		if err != nil {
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

	hosts := collectInternalHosts(cfg, events, samples, winBuckets, baseBuckets)
	rs, err := fingerprint.LoadRules(userRules, fingerprint.Options{InternalHosts: hosts})
	if err != nil {
		// userRules was already validated by loadUserRules, so this should not happen.
		out.Failures = append(out.Failures, fmt.Errorf("fingerprint rules: %w", err))
		return out
	}

	fpReport := rs.Group(toFingerprintSamples(samples))
	trafficRes, serviceTraffic := analyzeTraffic(winBuckets, baseBuckets, tcfg, runningUntil(trafficWin, src.Now))

	var baselineErrors map[fingerprint.Class]int
	if src.Errors != nil && trafficRes != nil && trafficRes.IsSpike && fpReport.Total > 0 && cfg.Lookback > 0 {
		lbFrom := win.From.Add(-cfg.Lookback)
		lbTo := win.From.Add(-time.Millisecond)
		if lbTo.After(lbFrom) {
			lbWin := event.Window{From: lbFrom, To: lbTo}
			baseSamples, w4, err := src.Errors.ErrorSamples(ctx, lbWin)
			appendPrefixed(&out.Warnings, src.Errors.Name()+": ", w4)
			if err != nil {
				out.Failures = append(out.Failures, fmt.Errorf("%s: baseline errors: %w", src.Errors.Name(), err))
				missing.BaselineErrors = true
			}
			// Keep partial samples (e.g., spans succeeded while logs failed) and
			// exclude anything at or after win.From so window errors never leak into baseline.
			filtered := filterBefore(baseSamples, win.From)
			if len(filtered) > 0 {
				baselineErrors = classCounts(rs, filtered)
			}
		}
	}

	candidates := rankChanges(events, fpReport, win, cfg.Lookback)
	expired, reachesNow := expiries(src, win)
	in := verdict.Input{
		Expiries:          expired,
		WindowReachesNow:  reachesNow,
		Errors:            fpReport,
		Candidates:        candidates,
		Traffic:           trafficRes,
		ServiceTraffic:    serviceTraffic,
		BaselineErrors:    baselineErrors,
		NoErrorSource:     src.Errors == nil && !src.ErrorsFailed,
		NoChangeSource:    cfg.Sources.GitHub == nil && cfg.Sources.ChangesFile == "",
		LateChanges:       lateChanges(events, fpReport, win),
		ProviderIncidents: providerIncidents(events, fpReport, win),
		Probes:            probeHistories(src.Probes),
		FirstSymptom:      firstSymptom(events, fpReport, win),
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
	return out
}

// incidentLead is how long before the first symptom a provider incident may
// start and still count: status pages are written by people during an
// outage, so their times can lag or lead ours (ADR-0013).
const incidentLead = 15 * time.Minute

// providerIncidents turns status-page events into verdict evidence: those
// marked relevant (impact above none, on a listed component) that overlap
// the time from incidentLead before the first symptom to the window's end.
func providerIncidents(events []event.Event, fp fingerprint.Report, win event.Window) []verdict.ProviderIncident {
	from := firstSymptom(events, fp, win).Add(-incidentLead)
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

// firstSymptom is the earliest symptom in win (symptomTargets), which is
// win.From when there is none.
func firstSymptom(events []event.Event, fp fingerprint.Report, win event.Window) time.Time {
	first := win.To
	for _, s := range symptomTargets(events, fp, win) {
		if s.Start.Before(first) {
			first = s.Start
		}
	}
	return first
}

// rankChangesAgainstRise ranks changes against the end of the rise bucket
// (verdict.RiseEnd) for each service whose errors rose, keeping each
// change's best score (ADR-0015 rule 4). Without an alert the first symptom
// is the window start, so rankChanges never sees a deploy made just before
// the rise; and the rise is only known to a bucket, so a deploy inside the
// rise bucket may have caused it too. Nil when there is no rise.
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
		for _, cand := range correlate.Rank(correlate.Symptom{Start: rise, Service: svc}, events, w) {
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
// SigNoz instance or appear in cfg.Services.
func collectInternalHosts(
	cfg *config.Config,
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
	for _, svc := range cfg.Services {
		add(svc)
	}
	// internal_hosts comes from the operator's own config, so unlike event
	// data it may name a whole domain (".corp.example").
	for _, h := range cfg.InternalHosts {
		if h = strings.TrimSpace(h); h != "" {
			seen[h] = true
		}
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

// rankChanges ranks changes against each failing service's earliest symptom in
// win, keeping each change's highest score so upstream error propagation does
// not hide a same-service deploy.
func rankChanges(
	events []event.Event,
	fp fingerprint.Report,
	win event.Window,
	lookback time.Duration,
) []correlate.Candidate {
	w := correlate.DefaultWeights()
	if lookback > 0 {
		w.Lookback = lookback
	}

	targets := symptomTargets(events, fp, win)
	// A change made after the incident had already started (a responder's
	// rollback or hotfix) cannot have caused it, even if it came before a
	// later cascaded symptom in another service.
	start := incidentStart(targets)
	events = slices.DeleteFunc(slices.Clone(events), func(e event.Event) bool {
		return isLateChange(e, start)
	})

	type changeKey struct {
		id     string
		source string
	}
	best := make(map[changeKey]correlate.Candidate)
	for _, sym := range targets {
		for _, cand := range correlate.Rank(sym, events, w) {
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

// incidentStart is the earliest of the symptom targets: when the incident
// began, for deciding which changes can have caused it.
func incidentStart(targets []correlate.Symptom) time.Time {
	start := targets[0].Start
	for _, sym := range targets[1:] {
		if sym.Start.Before(start) {
			start = sym.Start
		}
	}
	return start
}

// isLateChange reports whether e is a change made after the incident began.
func isLateChange(e event.Event, start time.Time) bool {
	return e.Kind == event.KindChange && e.Time.After(start)
}

// lateChanges counts the changes rankChanges leaves out because they came
// after the incident began (its start is firstSymptom's), once per change
// ID and source as rankChanges keys them, so the verdict does not read "no
// changes" as "none at all".
func lateChanges(events []event.Event, fp fingerprint.Report, win event.Window) int {
	start := incidentStart(symptomTargets(events, fp, win))
	type changeKey struct{ id, source string }
	seen := make(map[changeKey]bool)
	for _, e := range events {
		if isLateChange(e, start) {
			seen[changeKey{e.ID, e.Source}] = true
		}
	}
	return len(seen)
}

// minSymptomShare is the least share of the window's errors a service needs
// for its first error to count as a symptom when ranking changes.
const minSymptomShare = 0.10

// symptomTargets returns the earliest symptom time per failing service within
// win (falling back to the earliest unattributed symptom or win.From).
func symptomTargets(events []event.Event, fp fingerprint.Report, win event.Window) []correlate.Symptom {
	earliestBySvc := make(map[string]time.Time)
	record := func(svc string, t time.Time) {
		if t.IsZero() || t.Before(win.From) || t.After(win.To) {
			return
		}
		if prev, ok := earliestBySvc[svc]; !ok || t.Before(prev) {
			earliestBySvc[svc] = t
		}
	}

	for _, e := range events {
		if e.Kind == event.KindSymptom {
			record(e.Service, e.Time)
		}
	}
	// A service with only a stray error or two is not a failing service, so
	// it must not pull in a change made to it (for example one wallet error
	// right after a wallet config change, while orders is panicking).
	perSvc := make(map[string]int)
	for _, g := range fp.Groups {
		perSvc[g.Service] += g.Count
	}
	for _, g := range fp.Groups {
		if fp.Total > 0 && float64(perSvc[g.Service]) < minSymptomShare*float64(fp.Total) {
			continue
		}
		record(g.Service, g.First)
	}

	if len(earliestBySvc) == 0 {
		return []correlate.Symptom{{Start: win.From}}
	}
	// If we have service-attributed symptoms, drop the empty-service bucket so
	// unattributed alerts do not dilute service matching.
	if len(earliestBySvc) > 1 {
		delete(earliestBySvc, "")
	}
	svcs := slices.Sorted(maps.Keys(earliestBySvc))
	out := make([]correlate.Symptom, 0, len(svcs))
	for _, svc := range svcs {
		out = append(out, correlate.Symptom{Start: earliestBySvc[svc], Service: svc})
	}
	return out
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
