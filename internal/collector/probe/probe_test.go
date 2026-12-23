package probe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/collector/prometheus"
	"github.com/alloteyphil/wasitus/internal/event"
)

// Compile-time check: probe runs are spans for collector.Run.
var _ collector.SpanCollector = (*Collector)(nil)

const rng = 2 * time.Minute

// prober is a made-up probe result at one scrape time: ok false means the
// prober did not scrape then (a gap).
type prober func(t time.Time) (success, ok bool)

// fakeProm answers query_range for probe_success the way Prometheus would:
// each step is the lowest probe result scraped every 30s in (t-range, t]. It
// knows the targets by their exact query, so a query that does not quote the
// target the same way gets nothing.
type fakeProm struct {
	t       *testing.T
	mu      sync.Mutex
	targets map[string][]prober // per target, one prober per series
	failing map[string]bool     // targets whose query fails
	ranges  [][2]time.Time
}

func newFakeProm(t *testing.T) (*fakeProm, *prometheus.Client) {
	f := &fakeProm{t: t, targets: map[string][]prober{}, failing: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	c, err := prometheus.NewClient(prometheus.Options{URL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func (f *fakeProm) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		f.t.Errorf("parse form: %v", err)
	}
	num := func(k string) time.Time {
		v, err := strconv.ParseFloat(r.PostForm.Get(k), 64)
		if err != nil {
			f.t.Errorf("%s: %v", k, err)
		}
		return time.Unix(int64(v), 0).UTC()
	}
	start, end := num("start"), num("end")
	if r.PostForm.Get("step") != "60" {
		f.t.Errorf("step = %s, want 60", r.PostForm.Get("step"))
	}
	f.mu.Lock()
	f.ranges = append(f.ranges, [2]time.Time{start, end})
	f.mu.Unlock()
	q := r.PostForm.Get("query")
	for target, probers := range f.targets {
		want, err := prometheus.ProbeQuery("instance", target, rng)
		if err != nil {
			f.t.Fatal(err)
		}
		if q != want {
			continue
		}
		if f.failing[target] {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"status":"error","errorType":"unavailable","error":"overloaded"}`)
			return
		}
		var series []string
		for i, p := range probers {
			var vals []string
			for ts := start; !ts.After(end); ts = ts.Add(time.Minute) {
				v, seen := 1, false
				for s := ts.Add(-rng + 30*time.Second); !s.After(ts); s = s.Add(30 * time.Second) {
					if ok, scraped := p(s); scraped {
						seen = true
						if !ok {
							v = 0
						}
					}
				}
				if seen {
					vals = append(vals, fmt.Sprintf(`[%d,"%d"]`, ts.Unix(), v))
				}
			}
			series = append(series, fmt.Sprintf(`{"metric":{"instance":%q,"module":"m%d"},"values":[%s]}`, target, i, strings.Join(vals, ",")))
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[%s]}}`, strings.Join(series, ","))
		return
	}
	fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
}

// failsBetween probes successfully except from a to b (inclusive).
func failsBetween(a, b time.Time) prober {
	return func(t time.Time) (bool, bool) { return t.Before(a) || t.After(b), true }
}

func healthy(time.Time) (bool, bool) { return true, true }

const (
	mockpayURL = "https://api.mockpay.example/v1/ping"
	smsgwURL   = "https://api.smsgw.example/health"
)

func targets() []Target {
	return []Target{
		{Provider: "mockpay", Target: mockpayURL, Hosts: []string{"api.mockpay.example"}},
		{Provider: "smsgw", Target: smsgwURL, Hosts: []string{"api.smsgw.example"}},
	}
}

func collect(t *testing.T, c *Collector, w event.Window) ([]event.Event, error) {
	t.Helper()
	return c.Collect(context.Background(), w)
}

func later() func() time.Time { return func() time.Time { return t0.Add(30 * 24 * time.Hour) } }

func TestCollectHistory(t *testing.T) {
	win := event.Window{From: t0, To: t0.Add(time.Hour)}
	tests := []struct {
		name     string
		mockpay  []prober
		win      event.Window
		runs     string // describe() of mockpay's runs
		blips    int
		titles   []string
		warnings []string
	}{
		{
			// Failing scrapes 10:31:30 to 10:36:30. Step 10:32 is the first
			// whose range holds one; 10:38 the last; 10:39 passes, so the
			// run ends at 10:38.
			name:    "outage",
			mockpay: []prober{failsBetween(t0.Add(31*time.Minute+15*time.Second), t0.Add(36*time.Minute+45*time.Second))},
			win:     win, runs: "32-38",
			titles: []string{"mockpay probe failing (" + mockpayURL + ")"},
		},
		{
			name:    "a single failed probe is a blip",
			mockpay: []prober{failsBetween(t0.Add(20*time.Minute+30*time.Second), t0.Add(20*time.Minute+30*time.Second))},
			win:     win, runs: "", blips: 1,
			warnings: []string{"mockpay probe had 1 short failure(s) of a single failed probe, not counted as failing"},
		},
		{
			// Every other probe fails for 10 minutes: each range holds a
			// failure, so it is one run, not many blips.
			name: "alternating failures are a run",
			mockpay: []prober{func(t time.Time) (bool, bool) {
				in := !t.Before(t0.Add(10*time.Minute)) && t.Before(t0.Add(20*time.Minute))
				return !in || t.Second() == 30, true
			}},
			win: win, runs: "10-20",
		},
		{
			name:    "already failing when the window opens",
			mockpay: []prober{failsBetween(t0.Add(-time.Hour), t0.Add(5*time.Minute))},
			win:     win, runs: "!0-6",
			titles: []string{"mockpay probe failing (" + mockpayURL + "), already failing at 2026-11-26 10:00 UTC"},
		},
		{
			name:    "still failing at the end",
			mockpay: []prober{failsBetween(t0.Add(50*time.Minute), t0.Add(2*time.Hour))},
			win:     win, runs: "50-",
		},
		{
			// One prober saw the outage, the other did not: a failure seen by
			// any of them counts.
			name:    "several series are combined",
			mockpay: []prober{healthy, failsBetween(t0.Add(31*time.Minute+15*time.Second), t0.Add(36*time.Minute+45*time.Second))},
			win:     win, runs: "32-38",
		},
		{
			// 8 days is more than 10,000 one-minute steps: two requests. A
			// run across the boundary stays one run.
			name:    "chunk boundary",
			mockpay: []prober{failsBetween(t0.Add(9990*time.Minute), t0.Add(10010*time.Minute))},
			win:     event.Window{From: t0, To: t0.Add(8 * 24 * time.Hour)}, runs: "9990-10011",
		},
		{
			name: "gaps are warned about",
			mockpay: []prober{func(t time.Time) (bool, bool) {
				return true, t.Before(t0.Add(40 * time.Minute))
			}},
			win: win, runs: "",
			warnings: []string{"mockpay probe history has gaps (19 of 61 minutes missing); is range at least twice the scrape interval?"},
		},
		{
			name:     "no history",
			win:      win,
			warnings: []string{"no probe history for mockpay"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, client := newFakeProm(t)
			if tt.mockpay != nil {
				f.targets[mockpayURL] = tt.mockpay
			}
			f.targets[smsgwURL] = []prober{healthy}
			c := New(Options{Label: "instance", Range: rng, Targets: targets(), History: client}, later())
			evs, err := collect(t, c, tt.win)
			if err != nil {
				t.Fatal(err)
			}
			h := c.Histories()
			if len(h) != 2 || h[0].Provider != "mockpay" || h[1].Provider != "smsgw" {
				t.Fatalf("histories = %+v", h)
			}
			if long := tt.win.To.Sub(tt.win.From) > 10000*time.Minute; long && len(f.ranges) < 4 {
				t.Errorf("got %d requests, want two chunks per target", len(f.ranges))
			}
			if got := describe(h[0].Runs); got != tt.runs || h[0].Blips != tt.blips {
				t.Errorf("runs = %q, %d blips; want %q, %d", got, h[0].Blips, tt.runs, tt.blips)
			}
			if len(h[1].Runs) != 0 || h[1].Failed {
				t.Errorf("smsgw = %+v, want healthy", h[1])
			}
			if len(evs) != len(h[0].Runs) {
				t.Fatalf("got %d events for %d runs", len(evs), len(h[0].Runs))
			}
			for i, e := range evs {
				if err := e.Validate(); err != nil {
					t.Error(err)
				}
				if e.Kind != event.KindExternal || e.Source != Source || e.Attrs[AttrProvider] != "mockpay" ||
					e.Attrs[AttrHosts] != "api.mockpay.example" || !e.Time.Equal(h[0].Runs[i].Start) {
					t.Errorf("event = %+v", e)
				}
			}
			for i, want := range tt.titles {
				if evs[i].Title != want {
					t.Errorf("title = %q, want %q", evs[i].Title, want)
				}
			}
			warns := strings.Join(c.Warnings(), "\n")
			for _, w := range tt.warnings {
				if !strings.Contains(warns, w) {
					t.Errorf("warnings missing %q:\n%s", w, warns)
				}
			}
			if len(tt.warnings) == 0 && warns != "" {
				t.Errorf("unexpected warnings:\n%s", warns)
			}
		})
	}
}

// A window that ends in the future is read up to now: a probe failing now is
// still failing, and the minutes to come are not gaps.
func TestCollectWindowEndsLater(t *testing.T) {
	now := t0.Add(30*time.Minute + 20*time.Second)
	for _, tt := range []struct {
		name string
		from time.Time
		runs string
	}{
		{"still failing", t0, "5-"},
		{"window not begun", t0.Add(time.Hour), ""},
	} {
		f, client := newFakeProm(t)
		f.targets[mockpayURL] = []prober{func(ts time.Time) (bool, bool) { return ts.Before(t0.Add(5 * time.Minute)), !ts.After(now) }}
		f.targets[smsgwURL] = []prober{func(ts time.Time) (bool, bool) { return true, !ts.After(now) }}
		c := New(Options{Label: "instance", Range: rng, Targets: targets(), History: client}, func() time.Time { return now })
		if _, err := collect(t, c, event.Window{From: tt.from, To: t0.Add(2 * time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if got := describe(c.Histories()[0].Runs); got != tt.runs {
			t.Errorf("%s: runs = %q, want %q", tt.name, got, tt.runs)
		}
		if w := strings.Join(c.Warnings(), "\n"); strings.Contains(w, "gaps") {
			t.Errorf("%s: warnings blame gaps:\n%s", tt.name, w)
		}
	}
}

// A failed query leaves its target unknown, never healthy, and is a
// collector failure; the other targets are still read.
func TestCollectFailedQuery(t *testing.T) {
	f, client := newFakeProm(t)
	f.targets[mockpayURL] = []prober{healthy}
	f.targets[smsgwURL] = []prober{failsBetween(t0.Add(10*time.Minute), t0.Add(20*time.Minute))}
	f.failing[mockpayURL] = true
	c := New(Options{Label: "instance", Range: rng, Targets: targets(), History: client}, later())
	evs, err := collect(t, c, event.Window{From: t0, To: t0.Add(time.Hour)})
	if err == nil || !strings.Contains(err.Error(), "mockpay probe history") {
		t.Fatalf("error = %v, want mockpay's probe history failure", err)
	}
	h := c.Histories()
	if !h[0].Failed || len(h[0].Runs) != 0 {
		t.Errorf("mockpay = %+v, want failed", h[0])
	}
	if h[1].Failed || len(h[1].Runs) != 1 || len(evs) != 1 {
		t.Errorf("smsgw = %+v (%d events), want one run", h[1], len(evs))
	}
}

// A run that began before the window still reaches the timeline: the runner
// keeps spans that overlap the window.
func TestRunKeepsRunStartedBeforeWindow(t *testing.T) {
	f, client := newFakeProm(t)
	f.targets[mockpayURL] = []prober{failsBetween(t0.Add(-time.Hour), t0.Add(10*time.Minute))}
	f.targets[smsgwURL] = []prober{healthy}
	c := New(Options{Label: "instance", Range: rng, Targets: targets(), History: client}, later())
	// The window opens partway through a minute, after the first step.
	res := collector.Run(context.Background(), event.Window{From: t0.Add(30 * time.Second), To: t0.Add(time.Hour)}, []collector.Collector{c})
	if len(res.Failures) != 0 {
		t.Fatal(res.Failures)
	}
	if len(res.Events) != 1 || !strings.Contains(res.Events[0].Title, "already failing at 2026-11-26 10:00 UTC") {
		t.Fatalf("events = %+v, want the run already failing at 10:00", res.Events)
	}
}

func TestCollectWithoutHistorySource(t *testing.T) {
	c := New(Options{Label: "instance", Range: rng, Targets: targets()}, later())
	evs, err := collect(t, c, event.Window{From: t0, To: t0.Add(time.Hour)})
	if err != nil || len(evs) != 0 || len(c.Histories()) != 0 {
		t.Fatalf("got %v, %v, %v", evs, err, c.Histories())
	}
	if w := strings.Join(c.Warnings(), "\n"); !strings.Contains(w, "no sources.prometheus is configured, so probe history is not read") {
		t.Errorf("warnings = %q", w)
	}
}

// roundTripFunc lets a test answer without a network.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLiveProbes(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("live probe sent credentials: %v", r.Header)
		}
		switch r.URL.Path {
		case "/ok":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "x"})
			fmt.Fprint(w, "fine")
		case "/auth":
			w.WriteHeader(http.StatusUnauthorized)
		case "/down":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/moved":
			http.Redirect(w, r, "/down", http.StatusFound)
		}
	}))
	defer srv.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	now := t0.Add(time.Hour + 5*time.Minute) // the window ends 5 minutes ago
	tgts := []Target{
		{Provider: "a", Target: "a-ping", Live: true, LiveURL: srv.URL + "/ok"},
		{Provider: "b", Target: srv.URL + "/auth", Live: true},
		{Provider: "c", Target: srv.URL + "/down", Live: true},
		{Provider: "d", Target: srv.URL + "/moved", Live: true},
		{Provider: "e", Target: closedURL, Live: true},
		{Provider: "f", Target: srv.URL + "/ok"}, // not live
	}
	c := New(Options{Label: "instance", Range: rng, Targets: tgts, HTTP: srv.Client()}, func() time.Time { return now })
	if _, err := collect(t, c, event.Window{From: t0, To: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, r := range c.Live() {
		notes = append(notes, r.Note())
	}
	want := []string{
		"a probe from this machine now: reachable (200)",
		"b probe from this machine now: reachable (401)",
		"c probe from this machine now: failed (503)",
		"d probe from this machine now: reachable (302)",
		"e probe from this machine now: failed (no answer)",
	}
	if strings.Join(notes, "\n") != strings.Join(want, "\n") {
		t.Errorf("notes:\n%s\nwant:\n%s", strings.Join(notes, "\n"), strings.Join(want, "\n"))
	}
	for _, w := range want {
		if !strings.Contains(strings.Join(c.Warnings(), "\n"), w) {
			t.Errorf("warnings missing %q", w)
		}
	}
	mu.Lock()
	got := strings.Join(slices.Sorted(slices.Values(seen)), ",")
	mu.Unlock()
	// The redirect is not followed, and the one non-live target is not probed.
	if got != "GET /auth,GET /down,GET /moved,GET /ok" {
		t.Errorf("requests = %s", got)
	}

	// A past window: live probes describe only now, so none is sent.
	seen = nil
	c = New(Options{Label: "instance", Range: rng, Targets: tgts, HTTP: srv.Client()}, func() time.Time { return t0.Add(2 * time.Hour) })
	if _, err := collect(t, c, event.Window{From: t0, To: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if len(c.Live()) != 0 || len(seen) != 0 {
		t.Errorf("a past window sent live probes: %v %v", c.Live(), seen)
	}
}

func TestLiveProbeTimeout(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("live probe has no deadline")
		}
		return nil, context.DeadlineExceeded
	})}
	c := New(Options{Targets: []Target{{Provider: "mockpay", Target: mockpayURL, Live: true}}, HTTP: hc},
		func() time.Time { return t0.Add(time.Hour) })
	if _, err := collect(t, c, event.Window{From: t0, To: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if got := c.Live(); len(got) != 1 || got[0].Note() != "mockpay probe from this machine now: failed (timed out after 5s)" {
		t.Errorf("live = %+v", got)
	}

	bad := New(Options{Targets: []Target{{Provider: "x", Target: "http://[::1", Live: true}}, HTTP: hc}, func() time.Time { return t0.Add(time.Hour) })
	if _, err := collect(t, bad, event.Window{From: t0, To: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if got := bad.Live(); len(got) != 1 || got[0].Note() != "x probe from this machine now: failed (bad URL)" {
		t.Errorf("live = %+v", got)
	}
}

// Review regression: live probes ran one after another, 5s each, so a dozen
// slow targets used up the run's --timeout and left no time for the verdict.
// They now run at the same time, at most maxLiveProbes at once. Each request
// here waits until maxLiveProbes are in flight together; one at a time, the
// first would time out.
func TestLiveProbesRunConcurrently(t *testing.T) {
	var mu sync.Mutex
	inFlight, maxInFlight, arrived := 0, 0, 0
	release := make(chan struct{})
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		inFlight++
		arrived++
		maxInFlight = max(maxInFlight, inFlight)
		if arrived == maxLiveProbes {
			close(release)
		}
		mu.Unlock()
		defer func() { mu.Lock(); inFlight--; mu.Unlock() }()
		select {
		case <-release:
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})}
	var tgts []Target
	for i := range maxLiveProbes + 4 {
		tgts = append(tgts, Target{Provider: fmt.Sprintf("p%02d", i), Target: fmt.Sprintf("https://p%02d.example/ping", i), Live: true})
	}
	c := New(Options{Targets: tgts, HTTP: hc, LiveTimeout: 10 * time.Second}, func() time.Time { return t0.Add(time.Hour) })
	if _, err := collect(t, c, event.Window{From: t0, To: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	live := c.Live()
	if len(live) != len(tgts) {
		t.Fatalf("got %d results, want %d", len(live), len(tgts))
	}
	for i, r := range live {
		if r.Provider != tgts[i].Provider || !r.Reachable {
			t.Errorf("result %d = %+v, want %s reachable, in target order", i, r, tgts[i].Provider)
		}
	}
	if maxInFlight != maxLiveProbes {
		t.Errorf("at most %d probes were in flight, want %d", maxInFlight, maxLiveProbes)
	}
}

func TestLiveResultNote(t *testing.T) {
	r := LiveResult{Provider: "mockpay", Reachable: true, Status: 200, Problem: "close response: broken pipe"}
	if got := r.Note(); got != "mockpay probe from this machine now: reachable (200; close response: broken pipe)" {
		t.Errorf("Note() = %q", got)
	}
}
