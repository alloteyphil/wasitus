package main

import (
	"maps"
	"slices"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// The incident start (ADR-0016). Changes made after it are not candidates:
// a responder's rollback or hotfix must never be blamed. Errors that were
// already happening through the lookback (a client calling a service that
// is down, a noisy retry) must not set it at the window's first minute.

const (
	// minSymptomShare is the least share of the window's errors a service
	// needs for its first error to count as a symptom.
	minSymptomShare = 0.10
	// minServiceErrors is the least window errors (from groups that are not
	// ongoing) a service needs for its first error to count (ADR-0016 rule 3).
	minServiceErrors = 5
	// minOngoingLookback is the shortest lookback the ongoing test runs with
	// (rule 5): shorter, there is too little history to call errors ongoing.
	minOngoingLookback = 30 * time.Minute
	// ongoingSlice and ongoingSliceMin: a group is ongoing only if it has at
	// least ongoingSliceMin errors in every ongoingSlice of the lookback
	// (rule 2), so "seen twice an hour ago" is not "ongoing".
	ongoingSlice    = 10 * time.Minute
	ongoingSliceMin = 2
	// startBucket and ongoingRise: an ongoing group's start is the first
	// startBucket of the window in which its count exceeds ongoingRise times
	// its mean per startBucket in the lookback (rule 3).
	startBucket = 5 * time.Minute
	ongoingRise = 2.0
	// burstMin and burstSpan: a group starts at its first error that begins
	// burstMin of its errors within burstSpan, so isolated errors (a
	// background timeout every 10 minutes, a one-off blip) set no start
	// whatever the window's length (ADR-0018).
	burstMin  = 5
	burstSpan = 5 * time.Minute
)

// baselineSamples are the lookback's error samples (ADR-0016 rule 1), for the
// ongoing test. From is where the lookback began; Missing means the query
// failed, so nothing can be called ongoing (rule 5).
type baselineSamples struct {
	From    time.Time
	Samples []fingerprint.Sample
	Missing bool
}

// startModel is the incident start and what decided it.
type startModel struct {
	// Targets are the per-service symptom starts that changes are ranked
	// against. With no target left, one target at Start with no service.
	Targets []correlate.Symptom
	// Start is when the incident began: changes after it are dropped, and
	// FirstSymptom reports it (rule 6).
	Start time.Time
	// Before is the start without ADR-0016 (every symptom event, and every
	// error group over the share). Start is never earlier (rules 0 and 4).
	Before time.Time
	// Ongoing are the window's error groups that were already happening
	// through the lookback and set no start (rules 2 and 3).
	Ongoing []fingerprint.Group
	// AnyOngoing is true when some window group was already happening
	// through the lookback, whether or not it rose and set a start.
	AnyOngoing bool
	// Rising counts ongoing groups that more than doubled and so set a
	// start at the bucket where they did (rule 3).
	Rising int
	// Ignored counts symptom events in the window that are not fired alerts
	// (resolved and no-data alerts, error summaries): kept on the timeline,
	// never a start (rule 0).
	Ignored int
	// NoBurst counts the error groups whose first error is before Start but
	// that had no burst at or before it (ADR-0018). Zero unless Burst.
	NoBurst int
	// Burst is true when the start came from the burst model (ADR-0018),
	// which is used only when its start is later than the first-error one.
	Burst bool
}

// skippedGroup is a group that does not start at its first error (ADR-0018):
// it bursts later (At), or not at all (!OK).
type skippedGroup struct {
	g  fingerprint.Group
	at time.Time
	ok bool
}

// newStartModel computes the incident start for win. window are the window's
// error samples (fp is their report); base is nil when the lookback's
// samples were not fetched. events are every collected event, the lookback
// included.
//
// ADR-0018: the start is computed twice, each group starting at its first
// error (ADR-0016 as it was) and at its first burst. The burst model is used
// only when its start is later; on a tie or when it is earlier, the first
// model is, with its targets. So the start, and every service's target, is
// never earlier than ADR-0016 alone gives (decision 4).
func newStartModel(events []event.Event, fp fingerprint.Report, window []fingerprint.Sample, base *baselineSamples, win event.Window) startModel {
	first := buildStartModel(false, events, fp, window, base, win)
	burst := buildStartModel(true, events, fp, window, base, win)
	if !burst.Start.After(first.Start) {
		return first
	}
	burst.Burst = true
	return burst
}

// burstStart is the first of times (sorted) that begins burstMin of them
// within burstSpan: where a group's errors stop being isolated (ADR-0018).
// False when there is no burst.
func burstStart(times []time.Time) (time.Time, bool) {
	for i := 0; i+burstMin-1 < len(times); i++ {
		if times[i+burstMin-1].Sub(times[i]) < burstSpan {
			return times[i], true
		}
	}
	return time.Time{}, false
}

// buildStartModel is newStartModel with each group starting at its first
// error, or with burst, at its first burst.
func buildStartModel(burst bool, events []event.Event, fp fingerprint.Report, window []fingerprint.Sample, base *baselineSamples, win event.Window) startModel {
	// groupStart is where g starts; skipped collects the groups that would
	// have started at their first error but have no burst there.
	var skipped []skippedGroup
	groupStart := func(g fingerprint.Group) (time.Time, bool) {
		if !burst {
			return g.First, true
		}
		at, ok := burstStart(g.Times)
		if !ok || at.After(g.First) {
			skipped = append(skipped, skippedGroup{g: g, at: at, ok: ok})
		}
		return at, ok
	}
	legacy := legacyTargets(events, fp, win)
	before, _ := earliest(legacy)

	// Rule 0: among symptom events only fired alerts; errors only through
	// groups over the share. Never earlier than before.
	t0 := newTargets(win)
	ignored := 0
	for _, e := range events {
		if e.Kind != event.KindSymptom || !win.Contains(e.Time) {
			continue
		}
		if isFiredAlert(e) {
			t0.record(e.Service, e.Time)
		} else {
			ignored++
		}
	}
	shareCounts := servicesCounts(fp.Groups, nil)
	for _, g := range fp.Groups {
		if overShare(shareCounts[g.Service], fp.Total) {
			if at, ok := groupStart(g); ok {
				t0.record(g.Service, at)
			}
		}
	}
	start0, targets0 := laterStart(before, legacy, t0)

	m := startModel{Before: before, Ignored: ignored}
	if base == nil || base.Missing || win.From.Sub(base.From) < minOngoingLookback || len(fp.Groups) == 0 {
		// Rule 5: the ongoing test is off.
		m.Start, m.Targets = start0, targets0
		m.NoBurst = countBefore(skipped, m.Start)
		return m
	}
	skipped0 := skipped
	skipped = nil

	// Rules 2 and 3.
	hist := newHistory(base, win)
	firing := alertsFiringAt(events, base.From, win.From)
	ongoingStart := make(map[int]time.Time) // index in fp.Groups -> start
	ongoing := make(map[int]bool)
	for i, g := range fp.Groups {
		key := sigKey{g.Service, g.Signature}
		if firing[g.Service] || !hist.continuous(key) {
			continue
		}
		ongoing[i] = true
		if t, ok := hist.riseStart(key, window, win); ok {
			ongoingStart[i] = t
		} else {
			m.Ongoing = append(m.Ongoing, g)
		}
	}

	m.AnyOngoing = len(ongoing) > 0
	m.Rising = len(ongoingStart)
	if len(ongoing) == 0 {
		// Nothing was already happening: the total is unchanged, so the
		// start is rule 0's (the ADR's "equals the rule 0 start"). Applying
		// the 5-error minimum here could move it, breaking that invariant.
		m.Start, m.Targets = start0, targets0
		m.NoBurst = countBefore(skipped0, m.Start)
		return m
	}

	// The share is taken of the errors that can set a start; the 5-error
	// minimum counts only groups that are not ongoing.
	counted := func(i int) bool { _, ok := ongoingStart[i]; return !ongoing[i] || ok }
	total := 0
	for i, g := range fp.Groups {
		if counted(i) {
			total += g.Count
		}
	}
	shares := servicesCounts(fp.Groups, counted)
	fresh := servicesCounts(fp.Groups, func(i int) bool { return !ongoing[i] })

	t := newTargets(win)
	for _, e := range events {
		if e.Kind == event.KindSymptom && win.Contains(e.Time) && isFiredAlert(e) {
			t.record(e.Service, e.Time)
		}
	}
	for i, g := range fp.Groups {
		if !counted(i) || !overShare(shares[g.Service], total) {
			continue
		}
		if s, ok := ongoingStart[i]; ok {
			// A rising group needs only the share: the ADR's 5-error minimum
			// is for "groups that are not ongoing", and more than doubling
			// its own background is already its evidence.
			t.record(g.Service, s)
		} else if fresh[g.Service] >= minServiceErrors {
			if at, ok := groupStart(g); ok {
				t.record(g.Service, at)
			}
		}
	}
	// Rule 4: never earlier than the rule 0 start.
	m.Start, m.Targets = laterStart(start0, targets0, t)
	m.NoBurst = countBefore(append(skipped0, skipped...), m.Start)
	return m
}

// countBefore counts the distinct groups whose first error is before start
// and that have no burst at or before it: those the evidence reports as
// having "no burst before the start used". A group that burst before the
// start but was floored to it (ADR-0016 rule 4), or that set it with its
// burst, is not counted.
func countBefore(groups []skippedGroup, start time.Time) int {
	type key struct {
		class              fingerprint.Class
		service, signature string
	}
	seen := make(map[key]bool)
	for _, s := range groups {
		if s.g.First.Before(start) && (!s.ok || s.at.After(start)) {
			seen[key{s.g.Class, s.g.Service, s.g.Signature}] = true
		}
	}
	return len(seen)
}

// isFiredAlert reports whether e is an alert that fired (ADR-0016 rule 0).
func isFiredAlert(e event.Event) bool { return e.Attrs["state"] == "firing" }

func overShare(n, total int) bool {
	return total > 0 && float64(n) >= minSymptomShare*float64(total)
}

// servicesCounts sums group counts per service, over the groups keep allows
// (all when keep is nil).
func servicesCounts(groups []fingerprint.Group, keep func(int) bool) map[string]int {
	out := make(map[string]int)
	for i, g := range groups {
		if keep == nil || keep(i) {
			out[g.Service] += g.Count
		}
	}
	return out
}

// targets collects the earliest symptom per service within a window.
type targets struct {
	win event.Window
	by  map[string]time.Time
}

func newTargets(win event.Window) *targets {
	return &targets{win: win, by: make(map[string]time.Time)}
}

func (t *targets) record(svc string, at time.Time) {
	if at.IsZero() || at.Before(t.win.From) || at.After(t.win.To) {
		return
	}
	if prev, ok := t.by[svc]; !ok || at.Before(prev) {
		t.by[svc] = at
	}
}

// list returns the targets sorted by service. With service-attributed
// targets, the empty-service one is dropped, so an unattributed alert does
// not dilute service matching. Nil when there is none.
func (t *targets) list() []correlate.Symptom {
	by := maps.Clone(t.by)
	if len(by) > 1 {
		delete(by, "")
	}
	var out []correlate.Symptom
	for _, svc := range slices.Sorted(maps.Keys(by)) {
		out = append(out, correlate.Symptom{Start: by[svc], Service: svc})
	}
	return out
}

// symptoms is list, or one target at start when there is none.
func (t *targets) symptoms(start time.Time) []correlate.Symptom {
	if l := t.list(); len(l) > 0 {
		return l
	}
	return []correlate.Symptom{{Start: start}}
}

// laterStart picks the start and its targets (rules 0 and 4): t's own when
// its earliest target is not before floor; otherwise floor, with the
// targets that gave floor (floorTargets), none earlier than it. A target
// earlier than the start would make correlate.Rank drop a change made
// between the two although the change is not late: it would vanish, as if
// the start had moved earlier (review of PR #73). The floor's own targets
// keep their services, so a change keeps the score it had before.
func laterStart(floor time.Time, floorTargets []correlate.Symptom, t *targets) (time.Time, []correlate.Symptom) {
	l := t.list()
	if s, ok := earliest(l); ok && !s.Before(floor) {
		return s, l
	}
	out := slices.Clone(floorTargets)
	for i := range out {
		if out[i].Start.Before(floor) {
			out[i].Start = floor
		}
	}
	return floor, out
}

// earliest is the earliest target's start; false when there is none.
func earliest(targets []correlate.Symptom) (time.Time, bool) {
	if len(targets) == 0 {
		return time.Time{}, false
	}
	start := targets[0].Start
	for _, sym := range targets[1:] {
		if sym.Start.Before(start) {
			start = sym.Start
		}
	}
	return start, true
}

// legacyTargets are the symptom targets before ADR-0016: every symptom event
// in win, and the first error of each group whose service has at least
// minSymptomShare of the errors. With none, one target at win.From.
func legacyTargets(events []event.Event, fp fingerprint.Report, win event.Window) []correlate.Symptom {
	t := newTargets(win)
	for _, e := range events {
		if e.Kind == event.KindSymptom {
			t.record(e.Service, e.Time)
		}
	}
	counts := servicesCounts(fp.Groups, nil)
	for _, g := range fp.Groups {
		if overShare(counts[g.Service], fp.Total) {
			t.record(g.Service, g.First)
		}
	}
	return t.symptoms(win.From)
}

// sigKey identifies "the same error from the same service" across the
// window and the lookback: service and signature, without the class, which
// can differ between sets when a weak rule is corroborated in one only.
type sigKey struct{ service, signature string }

// history is the lookback's error counts per sigKey and slice.
type history struct {
	slices  int              // whole ongoingSlices in the lookback, counted back from the window's start
	buckets int              // whole startBuckets in those slices
	perKey  map[sigKey][]int // count per slice, slice 0 ending at the window's start
	total   map[sigKey]int   // count over the whole slices
}

func newHistory(base *baselineSamples, win event.Window) history {
	n := int(win.From.Sub(base.From) / ongoingSlice)
	h := history{
		slices:  n,
		buckets: n * int(ongoingSlice/startBucket),
		perKey:  make(map[sigKey][]int),
		total:   make(map[sigKey]int),
	}
	for _, s := range base.Samples {
		ago := win.From.Sub(s.Time)
		if ago <= 0 {
			continue
		}
		i := int((ago - 1) / ongoingSlice)
		if i >= n {
			continue
		}
		k := sigKey{s.Service, fingerprint.Signature(s)}
		if h.perKey[k] == nil {
			h.perKey[k] = make([]int, n)
		}
		h.perKey[k][i]++
		h.total[k]++
	}
	return h
}

// continuous reports whether k has at least ongoingSliceMin errors in every
// whole slice of the lookback (rule 2).
func (h history) continuous(k sigKey) bool {
	counts := h.perKey[k]
	if h.slices == 0 || counts == nil {
		return false
	}
	for _, c := range counts {
		if c < ongoingSliceMin {
			return false
		}
	}
	return true
}

// riseStart is the start of the first whole startBucket of the window,
// counted from its start, in which k's count exceeds ongoingRise times its
// lookback mean per bucket (rule 3).
func (h history) riseStart(k sigKey, window []fingerprint.Sample, win event.Window) (time.Time, bool) {
	if h.buckets == 0 {
		return time.Time{}, false
	}
	mean := float64(h.total[k]) / float64(h.buckets)
	n := int(win.To.Sub(win.From) / startBucket)
	counts := make([]int, n)
	for _, s := range window {
		if s.Service != k.service || s.Time.Before(win.From) {
			continue
		}
		i := int(s.Time.Sub(win.From) / startBucket)
		if i < n && fingerprint.Signature(s) == k.signature {
			counts[i]++
		}
	}
	for i, c := range counts {
		if float64(c) > ongoingRise*mean {
			return win.From.Add(time.Duration(i) * startBucket), true
		}
	}
	return time.Time{}, false
}

// alertsFiringAt returns the services with an alert that fired in [from, at)
// and had not resolved by at (rule 2: the incident is then under way).
// Alerts are told apart by source, rule name and fingerprint.
func alertsFiringAt(events []event.Event, from, at time.Time) map[string]bool {
	type alertKey struct{ source, rule, fp string }
	type state struct {
		service string
		firing  bool
		when    time.Time
	}
	last := make(map[alertKey]state)
	for _, e := range events {
		st := e.Attrs["state"]
		if e.Kind != event.KindSymptom || (st != "firing" && st != "resolved") ||
			e.Time.Before(from) || !e.Time.Before(at) {
			continue
		}
		k := alertKey{e.Source, e.Attrs["rule_name"], e.Attrs["fingerprint"]}
		if prev, ok := last[k]; !ok || !e.Time.Before(prev.when) {
			last[k] = state{service: e.Service, firing: st == "firing", when: e.Time}
		}
	}
	out := make(map[string]bool)
	for _, s := range last {
		if s.firing {
			out[s.service] = true
		}
	}
	return out
}

// startEvidence is what the verdict needs to know about the start (ADR-0016
// rule 7): the changes that are candidates only because it moved later
// (after the start before ADR-0016, not after the one used), once each.
func startEvidence(events []event.Event, sm startModel) verdict.StartInfo {
	info := verdict.StartInfo{
		At:              sm.Start,
		Moved:           sm.Start.After(sm.Before),
		OngoingGroups:   len(sm.Ongoing),
		RisingGroups:    sm.Rising,
		IgnoredSymptoms: sm.Ignored,
		NoBurstGroups:   sm.NoBurst,
	}
	if !info.Moved {
		return info
	}
	seen := make(map[verdict.ChangeRef]bool)
	for _, e := range events {
		ref := verdict.ChangeRef{Source: e.Source, ID: e.ID}
		if e.Kind == event.KindChange && isLateChange(e, sm.Before) && !isLateChange(e, sm.Start) && !seen[ref] {
			seen[ref] = true
			info.MovedChanges = append(info.MovedChanges, ref)
		}
	}
	return info
}
