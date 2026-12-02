package verdict

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/traffic"
)

// ProbeStep is one minute of a provider's probe history (ADR-0015).
type ProbeStep int8

const (
	ProbeMissing ProbeStep = iota // no sample
	ProbeFail                     // at least one probe failed in the range
	ProbePass                     // every probe passed
)

// ProbeHistory is one probed provider endpoint's history over the
// collection window.
type ProbeHistory struct {
	Provider string
	Target   string
	Hosts    []string    // lower case; hosts that are this provider
	First    time.Time   // the time of Steps[0]
	Steps    []ProbeStep // one per ProbeInterval
	Runs     []ProbeRun  // failure runs, in time order
	Failed   bool        // the query failed: unknown, never healthy
}

// ProbeRun is one failure run: failing from Start until End (nil: still
// failing at the end of the history).
type ProbeRun struct {
	Start          time.Time
	End            *time.Time
	AlreadyFailing bool // start unknown: failing when the history began or when it resumed after a gap
}

const (
	// ProbeInterval is the time between two probe history steps.
	ProbeInterval = time.Minute

	// probeLead is how long before the first symptom a probe failure may
	// start and still be listed or counted: probe times come from a
	// machine, so the allowance is shorter than a status page's.
	probeLead = 5 * time.Minute
	// probeLag is how long after the first symptom a probe failure may
	// start and still count, with error samples.
	probeLag = 15 * time.Minute
	// togetherBucket is the width of the buckets in which failures of
	// several providers count as failing together.
	togetherBucket = 5 * time.Minute
	// minComparisonCoverage is the share of a deciding run's steps a
	// comparison probe needs samples for.
	minComparisonCoverage = 0.8
	// riseChangeWindow is how long before the end of the rise bucket any
	// recorded change keeps rule 4 at low.
	riseChangeWindow = time.Hour
	// defaultTrafficBucket is used when Input.TrafficBucket is not set.
	defaultTrafficBucket = 5 * time.Minute
)

// rise is the start of the earliest rise bucket, and the service it came
// from.
type rise struct {
	at      time.Time
	service string
	result  traffic.Result
}

// FirstRise returns the start of the earliest rise bucket
// (traffic.Result.FirstRiseBucket) across the services whose window-wide
// error rate rose by at least 5 points over a comparable baseline, as in
// the status-page rule, and the names of those services, sorted ("" for
// in.Traffic). The analysis ranks changes against the rise for each of them
// (Input.RiseCandidates).
func FirstRise(in Input) (time.Time, []string, bool) {
	all := risingBuckets(in)
	if len(all) == 0 {
		return time.Time{}, nil, false
	}
	services := make([]string, len(all))
	for i, r := range all {
		services[i] = r.service
	}
	return earliest(all).at, services, true
}

// RiseEnd is the end of the earliest rise bucket (FirstRise plus
// in.TrafficBucket): the time changes are ranked against for rule 4, so a
// deploy made inside the rise bucket is seen too.
func RiseEnd(in Input) (time.Time, []string, bool) {
	at, services, ok := FirstRise(in)
	if !ok {
		return time.Time{}, nil, false
	}
	return at.Add(trafficBucket(in)), services, true
}

func trafficBucket(in Input) time.Duration {
	if in.TrafficBucket <= 0 {
		return defaultTrafficBucket
	}
	return in.TrafficBucket
}

// firstRise is the earliest rise bucket, with its service.
func firstRise(in Input) (rise, bool) {
	all := risingBuckets(in)
	if len(all) == 0 {
		return rise{}, false
	}
	return earliest(all), true
}

// risingBuckets returns each service, by name, whose error rate rose and
// that has a rise bucket.
func risingBuckets(in Input) []rise {
	var out []rise
	consider := func(svc string, r traffic.Result) {
		if rateComparable(r) && r.WindowErrorRate >= r.BaselineErrorRate+statusPageErrorRise-shareEpsilon && !r.FirstRiseBucket.IsZero() {
			out = append(out, rise{at: r.FirstRiseBucket, service: svc, result: r})
		}
	}
	// The same results risingErrors reads: every service, then in.Traffic.
	for _, svc := range slices.Sorted(maps.Keys(in.ServiceTraffic)) {
		consider(svc, in.ServiceTraffic[svc])
	}
	if in.Traffic != nil {
		consider("", *in.Traffic)
	}
	return out
}

// earliest returns the rise with the earliest bucket; the first by name on
// a tie.
func earliest(all []rise) rise {
	best := all[0]
	for _, r := range all[1:] {
		if r.at.Before(best.at) {
			best = r
		}
	}
	return best
}

// decidingRange is where a probe failure must fall to count (ADR-0015):
// without an error source, from 5 minutes before the rise to the end of the
// rise bucket; with error samples, from 5 minutes before the first symptom
// to 15 minutes after it. The range is half open.
func decidingRange(in Input) (from, to time.Time, ok bool) {
	if in.NoErrorSource {
		r, ok := firstRise(in)
		if !ok {
			return time.Time{}, time.Time{}, false
		}
		return r.at.Add(-probeLead), r.at.Add(trafficBucket(in)), true
	}
	if in.FirstSymptom.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	return in.FirstSymptom.Add(-probeLead), in.FirstSymptom.Add(probeLag), true
}

// overlaps reports whether run r was failing at some time in [from, to).
func (r ProbeRun) overlaps(from, to time.Time) bool {
	return r.Start.Before(to) && (r.End == nil || r.End.After(from))
}

// startsIn reports whether run r began in [from, to) at a known time. Only
// such a run can line up with the incident: a probe failing since long
// before (a wrong URL, an unrelated outage) or since the history began
// would otherwise be blamed for any later rise.
func (r ProbeRun) startsIn(from, to time.Time) bool {
	return !r.AlreadyFailing && !r.Start.Before(from) && r.Start.Before(to)
}

// failingTogether returns the providers, sorted, whose probes failed
// together: two or more providers each have a run that starts in [from, to)
// (startsIn) and overlaps the same 5-minute bucket.
func failingTogether(in Input, from, to time.Time) ([]string, bool) {
	for b := from.Truncate(togetherBucket); b.Before(to); b = b.Add(togetherBucket) {
		seen := map[string]bool{}
		for _, h := range in.Probes {
			for _, r := range h.Runs {
				if r.startsIn(from, to) && r.overlaps(b, b.Add(togetherBucket)) {
					seen[strings.ToLower(h.Provider)] = true
				}
			}
		}
		if len(seen) >= 2 {
			return slices.Sorted(maps.Keys(seen)), true
		}
	}
	return nil, false
}

// decideFromProbes is rule 4 of ADR-0015, without an error source: errors
// rose while one provider's probe started failing in the deciding range and
// was still failing in the rise bucket. A run that started earlier, or whose
// start is unknown, is evidence only. It reaches medium only with a healthy
// comparison probe, a change source that was configured and read, and no
// recorded change in the hour before the end of the rise bucket. It applies
// to no other cause: a probe never shows an account, limit or expiry problem.
func decideFromProbes(in Input, candidates []correlate.Candidate, _ Config) (Result, bool) {
	rs, ok := firstRise(in)
	if !ok || len(in.Probes) == 0 {
		return Result{}, false
	}
	from, to, _ := decidingRange(in)
	if _, together := failingTogether(in, from, to); together {
		return Result{}, false // rule 2: withProbes says why
	}
	var dh ProbeHistory
	var dr ProbeRun
	found := false
	riseTo := rs.at.Add(trafficBucket(in))
	for _, h := range in.Probes {
		for _, r := range h.Runs {
			// The provider must still be failing when our errors rise: a
			// run that ended before the rise bucket cannot have caused it
			// (review of ADR-0015, R3).
			if !r.startsIn(from, to) || !r.overlaps(rs.at, riseTo) {
				continue
			}
			if !found || cmp.Or(r.Start.Compare(dr.Start), cmp.Compare(h.Provider, dh.Provider)) < 0 {
				dh, dr, found = h, r, true
			}
		}
	}
	if !found {
		return Result{}, false
	}

	ev := []string{
		errorRateLine(rs.service, rs.result),
		fmt.Sprintf("%s probe started failing at %s UTC, as errors began to rise (from %s UTC); with no error source configured, this rests on the probe, not on what the errors said",
			dh.Provider, dr.Start.UTC().Format("15:04"), rs.at.UTC().Format("2006-01-02 15:04")),
	}
	comparison, healthy := healthyComparison(in, dh, dr)
	if healthy {
		ev = append(ev, fmt.Sprintf("%s probe stayed healthy over the same time, so our outbound network was working", comparison))
	} else {
		ev = append(ev, "no other provider's probe stayed healthy with full history over the same time, so a failure of our own outbound network is not ruled out")
	}
	// Any recorded change, to any service and whatever its score, in the
	// hour before the end of the rise bucket keeps rule 4 at low: the probe
	// alone cannot tell the provider's failure from ours, and a score
	// threshold misses a change to a service other than the one whose
	// errors rose (review of ADR-0015, R4).
	var near []correlate.Candidate
	for _, c := range in.RiseCandidates {
		if c.Before <= riseChangeWindow {
			near = append(near, c)
		}
	}
	near = sortedCandidates(near)
	change := len(near) > 0
	if change {
		c := near[0].Change
		ev = append(ev, fmt.Sprintf("%s at %s UTC came before or during the rise", c.Title, c.Time.UTC().Format("15:04")))
	}
	conf := ConfidenceLow
	switch {
	case in.Missing.Changes:
		// A change source failed, so "no change before the rise" is unknown.
		ev = append(ev, "a change source could not be read, so a change before or during the rise cannot be ruled out")
	case in.NoChangeSource:
		// Nothing was read, so "no change before the rise" is unknown too.
		ev = append(ev, "no change source is configured, so a change before or during the rise cannot be ruled out")
	case healthy && !change:
		conf = ConfidenceMedium
	}
	return Result{
		Side:       SideExternal,
		Cause:      CauseDependency,
		Confidence: conf,
		Evidence:   ev,
		Candidates: topN(candidates, maxCandidates),
	}, true
}

// healthyComparison returns another provider's probe whose steps during run
// r are present for at least 80% of them and all passing.
func healthyComparison(in Input, failing ProbeHistory, r ProbeRun) (string, bool) {
	for _, h := range in.Probes {
		if h.Failed || strings.EqualFold(h.Provider, failing.Provider) {
			continue
		}
		end := h.First.Add(time.Duration(len(h.Steps)) * ProbeInterval)
		if r.End != nil && r.End.Before(end) {
			end = *r.End
		}
		total, present, ok := 0, 0, true
		for i, s := range h.Steps {
			t := h.First.Add(time.Duration(i) * ProbeInterval)
			if t.Before(r.Start) || !t.Before(end) {
				continue
			}
			total++
			switch s {
			case ProbePass:
				present++
			case ProbeFail:
				present++
				ok = false
			}
		}
		if ok && total > 0 && float64(present) >= minComparisonCoverage*float64(total)-shareEpsilon {
			return h.Provider, true
		}
	}
	return "", false
}

// withProbes adds the probe evidence to r (ADR-0015): failure runs from 5
// minutes before the first symptom to the window's end (rule 1), whether a
// failing probe matches the failing dependency (rule 3), and probes of
// several providers failing together (rule 2), which caps an EXTERNAL /
// dependency verdict from error samples at low.
func withProbes(r Result, in Input) Result {
	if len(in.Probes) == 0 && !in.Missing.Probes {
		return r
	}
	from, to, ranged := decidingRange(in)
	var together []string
	if ranged {
		together, _ = failingTogether(in, from, to)
	}
	var unread []string
	for _, h := range in.Probes {
		if h.Failed {
			unread = append(unread, h.Provider)
		}
		for _, run := range h.Runs {
			if !in.FirstSymptom.IsZero() && run.End != nil && run.End.Before(in.FirstSymptom.Add(-probeLead)) {
				continue
			}
			if !in.WindowEnd.IsZero() && run.Start.After(in.WindowEnd) {
				continue
			}
			line := runLine(h.Provider, run)
			if !in.NoErrorSource && len(together) == 0 && ranged && r.Cause == CauseDependency && run.overlaps(from, to) &&
				dependencyNames(in.Errors, ProviderIncident{Provider: h.Provider, Hosts: h.Hosts}) {
				line += ", matching the failing dependency"
			}
			r.Evidence = append(r.Evidence, line)
		}
	}
	if len(together) > 0 {
		r.Evidence = append(r.Evidence, fmt.Sprintf("probes to several providers (%s) failed together; check our outbound network",
			strings.Join(together, ", ")))
		if !in.NoErrorSource && r.Cause == CauseDependency && r.Confidence != ConfidenceLow {
			r.Confidence = ConfidenceLow
			r.Evidence = append(r.Evidence, "failing outbound calls look like dependency errors, so the dependency verdict is capped at low")
		}
	}
	switch {
	case len(unread) > 0:
		r.Evidence = append(r.Evidence, fmt.Sprintf("probe history could not be read (%s), so a provider failure may be missing",
			strings.Join(unread, ", ")))
	case in.Missing.Probes:
		r.Evidence = append(r.Evidence, "probe history could not be read, so a provider failure may be missing")
	}
	return r
}

// runLine describes one failure run, such as "mockpay probe failed from
// 2026-11-26 10:31 to 10:52 UTC".
func runLine(provider string, r ProbeRun) string {
	start := r.Start.UTC()
	from := "from "
	if r.AlreadyFailing {
		from = "from before "
	}
	if r.End == nil {
		return fmt.Sprintf("%s probe failing %s%s UTC, still failing at the end of its history",
			provider, from, start.Format("2006-01-02 15:04"))
	}
	end := r.End.UTC()
	endLayout := "15:04"
	if !sameDay(start, end) {
		endLayout = "2006-01-02 15:04"
	}
	return fmt.Sprintf("%s probe failed %s%s to %s UTC", provider, from, start.Format("2006-01-02 15:04"), end.Format(endLayout))
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
