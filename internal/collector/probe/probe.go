// Package probe reads synthetic dependency probes (ADR-0015): whether a
// provider's endpoint answered, minute by minute, during the window, from a
// prober such as Prometheus's blackbox_exporter, and optionally whether it
// answers now, from the machine running wasitus.
//
// # History
//
// For each listed target, History reads
//
//	min by (<label>) (min_over_time(probe_success{<label>="<target>"}[<range>]))
//
// at a 1-minute step over the collection window. Each step reads failing (0:
// at least one probe failed in the range), passing (1) or missing (no
// sample). Failing steps are joined into a stretch, allowing gaps of up to 2
// missing steps; a passing step, or a longer gap, ends it. One failed probe
// is seen by range/step steps, so a stretch is a run only when it has at
// least range/step+1 failing steps. Shorter stretches are blips, counted in a
// note. Each run is one external event that starts at its first failing step
// and ends at the first step after it, moved back by range-step (the range
// would otherwise make every run end late). A run still failing at the last
// step has no end; one whose first failing step has no sample in the
// maxGapSteps steps before it (the first sample, or the first after a longer
// gap) says "already failing", because its real start is unknown: a probe
// failing all along can be split by a scrape gap.
//
// Missing samples are never read as healthy: a target with none gets a
// warning, and so does one missing more than 20% of its steps. A failed
// query is a collector failure and leaves that target unknown.
//
// # Live probes
//
// A target with live set gets one GET to its URL, only when the window ends
// at most 10 minutes before the run (a live probe describes now, not the
// past). It follows no redirect, sends no credentials or cookies, reads no
// body and gives up after 5 seconds. Live probes run at the same time (at
// most 16 at once), so together they take about one timeout. An answer below
// 500 is reachable; a 5xx,
// a timeout or no connection is failed. The result is a note only: it is
// never an event and never changes the verdict.
package probe

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector/prometheus"
	"github.com/alloteyphil/wasitus/internal/event"
)

const (
	// Source is the value of Event.Source for probe runs.
	Source = "probe"

	// Attribute keys on run events.
	AttrProvider = "provider"
	AttrTarget   = "target"
	AttrHosts    = "provider_hosts" // comma-separated, lower case

	// Step is the resolution of probe history.
	Step = prometheus.ProbeStep

	// LiveTimeout bounds one live probe.
	LiveTimeout = 5 * time.Second
	// maxLiveProbes is how many live probes run at once.
	maxLiveProbes = 16

	// NowSlack is how far before the run a window may end and still reach
	// now, as for expiry checks (ADR-0014).
	NowSlack = 10 * time.Minute

	// maxGapSteps is the longest gap of missing steps inside one stretch.
	maxGapSteps = 2
	// maxMissingShare is the share of missing steps above which a target's
	// history is reported as having gaps.
	maxMissingShare = 0.2

	userAgent = "wasitus"
)

// Target is one probed provider endpoint.
type Target struct {
	Provider string
	Target   string   // the probe label's value
	Hosts    []string // lower case; hosts that are this provider
	Live     bool
	LiveURL  string // the live probe's URL; Target when empty
}

func (t Target) liveURL() string {
	if t.LiveURL != "" {
		return t.LiveURL
	}
	return t.Target
}

// HistorySource reads probe_success; *prometheus.Client implements it.
type HistorySource interface {
	ProbeSuccess(ctx context.Context, label, target string, rng time.Duration, start, end time.Time) ([]prometheus.Sample, []string, error)
}

// Options configure a Collector.
type Options struct {
	Label   string        // the label holding the target
	Range   time.Duration // the min_over_time range, whole minutes
	Targets []Target
	// History reads probe history; nil when there is no Prometheus source,
	// and then only live probes run.
	History HistorySource
	// HTTP sends live probes; nil uses a default client. Redirects are never
	// followed and no cookie jar is used, whatever it sets.
	HTTP *http.Client
	// LiveTimeout bounds each live probe; LiveTimeout when zero.
	LiveTimeout time.Duration
}

func (c *Collector) liveTimeout() time.Duration {
	if c.opts.LiveTimeout > 0 {
		return c.opts.LiveTimeout
	}
	return LiveTimeout
}

// StepValue is one step of probe history.
type StepValue int8

const (
	StepMissing StepValue = iota // no sample
	StepFail                     // at least one probe failed in the range
	StepPass                     // every probe passed
)

// Run is one stretch of failing probes long enough to count.
type Run struct {
	Start          time.Time  // the first failing step
	End            *time.Time // nil while still failing at the last step
	AlreadyFailing bool       // failing at the first sample or right after a longer gap, so the real start is unknown
	FailingSteps   int
}

// History is one target's probe history over the collection window.
type History struct {
	Target
	First  time.Time   // the time of Steps[0]
	Steps  []StepValue // one per Step
	Runs   []Run
	Blips  int  // stretches too short to be runs
	Failed bool // the query failed: unknown, never healthy
}

// LiveResult is the outcome of one live probe.
type LiveResult struct {
	Provider  string
	URL       string
	Reachable bool
	Status    int    // the HTTP status; 0 when there was no answer
	Problem   string // why it failed without a status, or what went wrong after it
}

// Note is the one-line description of r.
func (r LiveResult) Note() string {
	state := "failed"
	if r.Reachable {
		state = "reachable"
	}
	var parts []string
	if r.Status != 0 {
		parts = append(parts, strconv.Itoa(r.Status))
	}
	if r.Problem != "" {
		parts = append(parts, r.Problem)
	}
	detail := strings.Join(parts, "; ")
	return fmt.Sprintf("%s probe from this machine now: %s (%s)", r.Provider, state, detail)
}

// Collector puts probe failure runs on the timeline and keeps each target's
// history for the verdict.
type Collector struct {
	opts Options
	now  func() time.Time
	http *http.Client

	mu        sync.Mutex
	histories []History
	live      []LiveResult
	warnings  []string
}

// New returns a collector. now is the clock (time.Now outside tests).
func New(opts Options, now func() time.Time) *Collector {
	hc := &http.Client{}
	if opts.HTTP != nil {
		cp := *opts.HTTP
		hc = &cp
	}
	hc.Jar = nil
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Collector{opts: opts, now: now, http: hc}
}

// Name implements collector.Collector.
func (c *Collector) Name() string { return Source }

// EventsAreSpans marks the collector as a collector.SpanCollector: a run that
// began before the window and still overlaps it stays on the timeline.
func (c *Collector) EventsAreSpans() {}

// Histories returns each target's history from the last Collect call, in
// the order the targets were given. Targets are absent when there is no
// history source.
func (c *Collector) Histories() []History {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.histories)
}

// Live returns the live probe results from the last Collect call.
func (c *Collector) Live() []LiveResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.live)
}

// Warnings returns the notes and warnings from the last Collect call.
func (c *Collector) Warnings() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.warnings)
}

// Collect implements collector.Collector. A failed query fails only its
// target; the others still run, and their errors are joined.
func (c *Collector) Collect(ctx context.Context, w event.Window) ([]event.Event, error) {
	var (
		events    []event.Event
		histories []History
		warnings  []string
		errs      []error
	)
	if c.opts.History == nil {
		warnings = append(warnings, "no sources.prometheus is configured, so probe history is not read; live probes describe only now")
	} else {
		for _, t := range c.opts.Targets {
			h, warns, err := c.history(ctx, t, w)
			warnings = append(warnings, warns...)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s probe history: %w", t.Provider, err))
			}
			histories = append(histories, h)
			events = append(events, runEvents(h, c.opts.Range)...)
		}
	}

	var live []LiveResult
	if now := c.now(); !w.To.Before(now.Add(-NowSlack)) {
		live = c.probeAllNow(ctx)
		for _, r := range live {
			warnings = append(warnings, r.Note())
		}
	}

	c.mu.Lock()
	c.histories, c.live, c.warnings = histories, live, warnings
	c.mu.Unlock()
	return events, errors.Join(errs...)
}

// history reads one target's history over w, up to now, and finds its runs.
func (c *Collector) history(ctx context.Context, t Target, w event.Window) (History, []string, error) {
	first, last := w.From.Truncate(Step), w.To.Truncate(Step)
	// Minutes that have not happened yet are not gaps: counting them would end
	// a run that is still failing.
	if now := c.now().Truncate(Step); now.Before(last) {
		last = now
	}
	if last.Before(first) {
		last = first // the window has not begun: one step, with no sample
	}
	h := History{Target: t, First: first, Steps: make([]StepValue, int(last.Sub(first)/Step)+1)}
	samples, qw, err := c.opts.History.ProbeSuccess(ctx, c.opts.Label, t.Target, c.opts.Range, first, last)
	var warns []string
	for _, s := range qw {
		warns = append(warns, t.Provider+" probe query: "+s)
	}
	if err != nil {
		h.Failed = true
		return h, warns, err
	}
	present := 0
	for _, s := range samples {
		off := s.Time.Sub(first)
		if off < 0 || off%Step != 0 {
			continue
		}
		i := int(off / Step)
		if i >= len(h.Steps) || h.Steps[i] != StepMissing {
			continue
		}
		present++
		h.Steps[i] = StepPass
		if s.Value < 1 {
			h.Steps[i] = StepFail
		}
	}
	switch missing := len(h.Steps) - present; {
	case present == 0:
		warns = append(warns, "no probe history for "+t.Provider)
	case float64(missing) > maxMissingShare*float64(len(h.Steps)):
		warns = append(warns, fmt.Sprintf("%s probe history has gaps (%d of %d minutes missing); is range at least twice the scrape interval?",
			t.Provider, missing, len(h.Steps)))
	}
	h.Runs, h.Blips = FindRuns(h.Steps, first, c.opts.Range)
	if h.Blips > 0 {
		warns = append(warns, fmt.Sprintf("%s probe had %d short failure(s) of a single failed probe, not counted as failing", t.Provider, h.Blips))
	}
	return h, warns, nil
}

// FindRuns finds the failure runs in steps, the first of which is at first,
// for a min_over_time range rng (see the package comment). It returns the
// runs in time order and the number of shorter stretches (blips).
func FindRuns(steps []StepValue, first time.Time, rng time.Duration) ([]Run, int) {
	need := int(rng/Step) + 1
	at := func(i int) time.Time { return first.Add(time.Duration(i) * Step) }
	var runs []Run
	blips := 0
	start, lastFail, fails := -1, -1, 0
	// lastPresent is the latest step with a sample; unknownStart is set when
	// the open stretch began with no sample in the maxGapSteps steps before
	// it: at the first sample, or right after a longer gap. The probe may
	// have been failing all through the gap (a wrong URL split by a scrape
	// outage), so the stretch's start is not a known time.
	lastPresent, unknownStart := -1, false
	// end closes the open stretch; next is the first step after it (a
	// passing step, or the one after the last failure for a gap), or -1
	// when it is still failing.
	end := func(next int) {
		if fails >= need {
			r := Run{Start: at(start), AlreadyFailing: unknownStart, FailingSteps: fails}
			if next >= 0 {
				e := at(next).Add(-(rng - Step))
				r.End = &e
			}
			runs = append(runs, r)
		} else {
			blips++
		}
		start, fails = -1, 0
	}
	for i, v := range steps {
		switch v {
		case StepFail:
			if start < 0 {
				start = i
				unknownStart = lastPresent < 0 || i-lastPresent-1 > maxGapSteps
			}
			lastFail = i
			lastPresent = i
			fails++
		case StepPass:
			if start >= 0 {
				end(i)
			}
			lastPresent = i
		case StepMissing:
			if start >= 0 && i-lastFail > maxGapSteps {
				end(lastFail + 1)
			}
		}
	}
	if start >= 0 {
		end(-1)
	}
	return runs, blips
}

// runEvents turns h's runs into timeline events.
func runEvents(h History, rng time.Duration) []event.Event {
	if len(h.Runs) == 0 {
		return nil
	}
	fp := fnv.New64a()
	fmt.Fprintf(fp, "%s\x00%s", strings.ToLower(h.Provider), h.Target.Target)
	id := fp.Sum64()
	out := make([]event.Event, 0, len(h.Runs))
	for _, r := range h.Runs {
		title := fmt.Sprintf("%s probe failing (%s)", h.Provider, h.Target.Target)
		if r.AlreadyFailing {
			title += ", already failing at " + r.Start.UTC().Format("2006-01-02 15:04") + " UTC"
		}
		out = append(out, event.Event{
			ID:       fmt.Sprintf("probe:%x:%d", id, r.Start.UnixMilli()),
			Time:     r.Start,
			End:      r.End,
			Kind:     event.KindExternal,
			Source:   Source,
			Title:    title,
			Severity: event.SeverityWarning,
			Attrs: map[string]string{
				AttrProvider: h.Provider,
				AttrTarget:   h.Target.Target,
				AttrHosts:    strings.Join(h.Hosts, ","),
				"range":      rng.String(),
			},
		})
	}
	return out
}

// probeAllNow sends the live probes at the same time, at most
// maxLiveProbes at once, so they take about one timeout in all instead of
// one each out of the run's --timeout. Results are in target order.
func (c *Collector) probeAllNow(ctx context.Context) []LiveResult {
	var targets []Target
	for _, t := range c.opts.Targets {
		if t.Live {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 || ctx.Err() != nil {
		return nil
	}
	out := make([]LiveResult, len(targets))
	sem := make(chan struct{}, maxLiveProbes)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = c.probeNow(ctx, t)
		}()
	}
	wg.Wait()
	return out
}

// probeNow sends one live probe to t.
func (c *Collector) probeNow(ctx context.Context, t Target) LiveResult {
	r := LiveResult{Provider: t.Provider, URL: t.liveURL()}
	ctx, cancel := context.WithTimeout(ctx, c.liveTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		r.Problem = "bad URL"
		return r
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			r.Problem = "timed out after " + c.liveTimeout().String()
		} else {
			r.Problem = "no answer"
		}
		return r
	}
	// The body is never read: the status is the whole answer.
	if err := resp.Body.Close(); err != nil {
		r.Problem = "close response: " + err.Error()
	}
	r.Status = resp.StatusCode
	r.Reachable = resp.StatusCode < http.StatusInternalServerError
	return r
}
