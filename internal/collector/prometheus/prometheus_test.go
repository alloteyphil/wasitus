package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

var t0 = time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)

// Compile-time checks that the types fit the analysis and the runner.
var (
	_ collector.TrafficSource = (*Client)(nil)
	_ collector.Collector     = (*Collector)(nil)
)

// fakeProm answers query_range from canned results keyed by the query's
// leading text, and records every request.
type fakeProm struct {
	t       *testing.T
	mu      sync.Mutex
	reqs    []*http.Request
	forms   []url.Values
	results map[string]func(start, end time.Time, step time.Duration) string
	status  int
	body    string
}

func newFake(t *testing.T) (*fakeProm, *httptest.Server) {
	f := &fakeProm{t: t, results: map[string]func(time.Time, time.Time, time.Duration) string{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeProm) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		f.t.Errorf("parse form: %v", err)
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.forms = append(f.forms, r.PostForm)
	f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.body))
		return
	}
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/api/v1/query_range") {
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	}
	start, end, step := parseRange(f.t, r.PostForm)
	q := r.PostForm.Get("query")
	for prefix, fn := range f.results {
		if strings.HasPrefix(q, prefix) {
			_, _ = w.Write([]byte(fn(start, end, step)))
			return
		}
	}
	_, _ = w.Write([]byte(matrix()))
}

func parseRange(t *testing.T, f url.Values) (time.Time, time.Time, time.Duration) {
	t.Helper()
	num := func(k string) float64 {
		v, err := strconv.ParseFloat(f.Get(k), 64)
		if err != nil {
			t.Fatalf("%s = %q: %v", k, f.Get(k), err)
		}
		return v
	}
	return time.UnixMilli(int64(num("start") * 1e3)).UTC(), time.UnixMilli(int64(num("end") * 1e3)).UTC(),
		time.Duration(num("step") * float64(time.Second))
}

// seriesJSON is one matrix series; values maps timestamps to values.
type seriesJSON struct {
	labels map[string]string
	values map[time.Time]string
}

func matrix(ss ...seriesJSON) string {
	type result struct {
		Metric map[string]string `json:"metric"`
		Values [][2]any          `json:"values"`
	}
	res := make([]result, 0, len(ss))
	for _, s := range ss {
		r := result{Metric: s.labels}
		for ts, v := range s.values {
			r.Values = append(r.Values, [2]any{float64(ts.UnixMilli()) / 1e3, v})
		}
		res = append(res, r)
	}
	b, _ := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": res}})
	return string(b)
}

// every returns v at each step from start to end inclusive.
func every(start, end time.Time, step time.Duration, v string) map[time.Time]string {
	m := map[time.Time]string{}
	for ts := start; !ts.After(end); ts = ts.Add(step) {
		m[ts] = v
	}
	return m
}

func newClient(t *testing.T, srv *httptest.Server, change func(*Options)) *Client {
	t.Helper()
	opts := Options{URL: srv.URL}
	if change != nil {
		change(&opts)
	}
	c, err := NewClient(opts, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewClientValidates(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		want string
	}{
		{"no URL", Options{}, "must be an http or https URL"},
		{"bad scheme", Options{URL: "ftp://prom"}, "must be an http or https URL"},
		{"both auths", Options{URL: "http://p", BearerToken: "t", BasicUser: "u"}, "not both"},
		{"only requests", Options{URL: "http://p", Requests: "sum(x[$bucket])"}, "both the requests and errors"},
		{"no placeholder", Options{URL: "http://p", Requests: "sum(x[5m])", Errors: "sum(y[$bucket])"}, "requests query must use $bucket"},
	}
	for _, tt := range tests {
		if _, err := NewClient(tt.opts, nil); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
	}
	c, err := NewClient(Options{URL: "https://prom.example/api/prom/", ServiceLabel: "service_name"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := DefaultQueries("service_name"); c.requests != want || !strings.Contains(c.requests, "by (service_name)") {
		t.Errorf("default requests = %q", c.requests)
	}
	if c.Name() != Source {
		t.Errorf("Name() = %q", c.Name())
	}
}

func TestTrafficBuckets(t *testing.T) {
	f, srv := newFake(t)
	step := 5 * time.Minute
	win := event.Window{From: t0, To: t0.Add(15 * time.Minute)} // buckets 09:00, 09:05, 09:10
	f.results["sum by (job) (increase(http_server_request_duration_seconds_count[5m]))"] = func(start, end time.Time, _ time.Duration) string {
		return matrix(
			seriesJSON{map[string]string{"job": "storefront"}, map[time.Time]string{
				start: "600.4", start.Add(step): "599.6", end: "1200.5",
			}},
			// Split by another label: added to storefront.
			seriesJSON{map[string]string{"job": "storefront", "instance": "b"}, map[time.Time]string{start: "10"}},
			seriesJSON{map[string]string{"instance": "x"}, map[time.Time]string{start: "5"}},
			seriesJSON{map[string]string{"job": "orders"}, map[time.Time]string{start.Add(step): "-3"}},
		)
	}
	f.results["sum by (job) (increase(http_server_request_duration_seconds_count{"] = func(start, _ time.Time, _ time.Duration) string {
		return matrix(seriesJSON{map[string]string{"job": "storefront"}, map[time.Time]string{start: "3", start.Add(step): "NaN"}})
	}

	got, warns, err := newClient(t, srv, nil).TrafficBuckets(context.Background(), win, step)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]collector.TrafficBucket{
		// The point at 09:05 is the bucket that starts at 09:00.
		"storefront": {
			{Start: t0, Requests: 610, Errors: 3},
			{Start: t0.Add(step), Requests: 600, Errors: 0},
			{Start: t0.Add(2 * step), Requests: 1201, Errors: 0},
		},
		"orders": {{Start: t0.Add(step), Requests: 0}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("buckets =\n%v\nwant\n%v", got, want)
	}
	joined := strings.Join(warns, "\n")
	for _, w := range []string{`1 series without a "job" label`, "1 point(s) were not finite"} {
		if !strings.Contains(joined, w) {
			t.Errorf("warnings %q missing %q", joined, w)
		}
	}

	// The requests were evaluated from the end of the first bucket.
	form := f.forms[0]
	if form.Get("start") != strconv.FormatInt(t0.Add(step).Unix(), 10) || form.Get("end") != strconv.FormatInt(win.To.Unix(), 10) || form.Get("step") != "300" {
		t.Errorf("range = start %s end %s step %s", form.Get("start"), form.Get("end"), form.Get("step"))
	}
}

func TestTrafficBucketsCustomQueriesAndLabel(t *testing.T) {
	f, srv := newFake(t)
	f.results["sum by (app) (increase(http_requests_total[1m]))"] = func(start, _ time.Time, _ time.Duration) string {
		return matrix(seriesJSON{map[string]string{"app": "api"}, map[time.Time]string{start: "42"}})
	}
	c := newClient(t, srv, func(o *Options) {
		o.ServiceLabel = "app"
		o.Requests = "sum by (app) (increase(http_requests_total[$bucket]))"
		o.Errors = `sum by (app) (increase(http_requests_total{code=~"5.."}[$bucket]))`
	})
	got, _, err := c.TrafficBuckets(context.Background(), event.Window{From: t0, To: t0.Add(time.Minute)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["api"]) != 1 || got["api"][0].Requests != 42 || !got["api"][0].Start.Equal(t0) {
		t.Errorf("got %v", got)
	}
	if q := f.forms[1].Get("query"); q != `sum by (app) (increase(http_requests_total{code=~"5.."}[1m]))` {
		t.Errorf("errors query = %q", q)
	}
}

func TestTrafficBucketsSplitsLongRanges(t *testing.T) {
	f, srv := newFake(t)
	step := time.Minute
	win := event.Window{From: t0, To: t0.Add(time.Duration(maxPoints+500) * step)}
	_, _, err := newClient(t, srv, nil).TrafficBuckets(context.Background(), win, step)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.forms) != 4 { // two chunks each for requests and errors
		t.Fatalf("requests = %d, want 4", len(f.forms))
	}
	for _, form := range f.forms {
		s, e, st := parseRange(t, form)
		if n := int(e.Sub(s)/st) + 1; n > maxPoints {
			t.Errorf("chunk asks for %d points", n)
		}
	}
	s2, _, _ := parseRange(t, f.forms[1])
	_, e1, _ := parseRange(t, f.forms[0])
	if !s2.Equal(e1.Add(step)) {
		t.Errorf("chunks overlap or leave a gap: first ends %v, second starts %v", e1, s2)
	}
}

func TestQueryErrors(t *testing.T) {
	win := event.Window{From: t0, To: t0.Add(5 * time.Minute)}
	tests := []struct {
		name   string
		status int
		body   string
		want   string
		fatal  bool
	}{
		{"unauthorized", 401, "", "unauthorized", true},
		{"forbidden", 403, "", "forbidden", true},
		{"bad query", 400, `{"status":"error","errorType":"bad_data","error":"parse error: unexpected \"}\""}`, `HTTP 400: bad_data: parse error`, false},
		{"timeout", 503, `{"status":"error","errorType":"timeout","error":"query timed out"}`, "HTTP 503: timeout: query timed out", false},
		{"not json", 502, "<html>bad gateway</html>", "HTTP 502: Bad Gateway", false},
		{"status error with 200", 200, `{"status":"error","errorType":"execution","error":"too many samples"}`, "query failed: execution: too many samples", false},
		{"not a matrix", 200, `{"status":"success","data":{"resultType":"vector","result":[]}}`, `expected a matrix result, got "vector"`, false},
		{"garbage", 200, `{`, "decode response", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFake(t)
			f.status, f.body = tt.status, tt.body
			_, _, err := newClient(t, srv, nil).TrafficBuckets(context.Background(), win, 5*time.Minute)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if IsFatal(err) != tt.fatal {
				t.Errorf("IsFatal = %v, want %v", IsFatal(err), tt.fatal)
			}
		})
	}
}

func TestAuthAndPath(t *testing.T) {
	f, srv := newFake(t)
	win := event.Window{From: t0, To: t0.Add(5 * time.Minute)}

	c, err := NewClient(Options{URL: srv.URL + "/api/prom", BearerToken: "tok"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.TrafficBuckets(context.Background(), win, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	r := f.reqs[0]
	if r.URL.Path != "/api/prom/api/v1/query_range" {
		t.Errorf("path = %q, want the prefix kept", r.URL.Path)
	}
	if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("User-Agent") != userAgent {
		t.Errorf("headers = %v", r.Header)
	}

	c = newClient(t, srv, func(o *Options) { o.BasicUser, o.BasicPassword = "123456", "secret" })
	if _, _, err := c.TrafficBuckets(context.Background(), win, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if u, p, ok := f.reqs[2].BasicAuth(); !ok || u != "123456" || p != "secret" {
		t.Errorf("basic auth = %q %q %v", u, p, ok)
	}
}

func TestRefusesCrossHostRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("credentials followed a redirect to %s", r.Host)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := newClient(t, srv, func(o *Options) { o.BearerToken = "tok" })
	_, _, err := c.TrafficBuckets(context.Background(), event.Window{From: t0, To: t0.Add(5 * time.Minute)}, 5*time.Minute)
	if err == nil || !strings.Contains(err.Error(), "cross-host redirect") {
		t.Errorf("err = %v, want a refused redirect", err)
	}
}

func TestOversizedResponse(t *testing.T) {
	f, srv := newFake(t)
	f.status, f.body = 200, strings.Repeat("x", 100)
	c := newClient(t, srv, nil)
	c.maxBody = 10
	_, _, err := c.TrafficBuckets(context.Background(), event.Window{From: t0, To: t0.Add(5 * time.Minute)}, 5*time.Minute)
	if err == nil || !strings.Contains(err.Error(), "larger than 10 bytes") {
		t.Errorf("err = %v", err)
	}
}

func TestCancelledContext(t *testing.T) {
	_, srv := newFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := newClient(t, srv, nil).TrafficBuckets(ctx, event.Window{From: t0, To: t0.Add(5 * time.Minute)}, 5*time.Minute)
	if !errors.Is(err, context.Canceled) || !IsFatal(err) {
		t.Errorf("err = %v, want a fatal context.Canceled", err)
	}
}

func TestAlerts(t *testing.T) {
	f, srv := newFake(t)
	m := time.Minute
	win := event.Window{From: t0, To: t0.Add(30 * m)}
	high5xx := map[string]string{"__name__": "ALERTS", "alertname": "High5xx", "alertstate": "firing", "job": "wallet-service", "severity": "critical"}
	latency := map[string]string{"__name__": "ALERTS", "alertname": "SlowCheckout", "alertstate": "firing", "job": "storefront"}
	early := map[string]string{"__name__": "ALERTS", "alertname": "DiskFull", "alertstate": "firing", "severity": "info"}
	f.results[alertsQuery] = func(start, end time.Time, step time.Duration) string {
		if !start.Equal(t0.Add(-m)) || !end.Equal(win.To) || step != m {
			t.Errorf("alert range = %v..%v step %v", start, end, step)
		}
		// High5xx fires 09:03-09:07, then again 09:12 to the end of the window.
		v := every(t0.Add(3*m), t0.Add(7*m), m, "1")
		for k, x := range every(t0.Add(12*m), end, m, "1") {
			v[k] = x
		}
		return matrix(
			seriesJSON{high5xx, v},
			seriesJSON{latency, every(t0.Add(20*m), t0.Add(21*m), m, "1")},
			// Already firing before the window: no FIRED event, only RESOLVED.
			seriesJSON{early, every(start, t0.Add(2*m), m, "1")},
		)
	}

	events, _, err := newClient(t, srv, nil).Alerts(context.Background(), win)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		at      string
		title   string
		service string
		sev     event.Severity
		end     string
	}
	var got []row
	for _, e := range events {
		if err := e.Validate(); err != nil {
			t.Errorf("invalid event %q: %v", e.ID, err)
		}
		end := ""
		if e.End != nil {
			end = e.End.Format("15:04")
		}
		got = append(got, row{e.Time.Format("15:04"), e.Title, e.Service, e.Severity, end})
	}
	want := []row{
		// Same minute: ordered by ID, which is stable across runs.
		{"09:03", "Alert RESOLVED: DiskFull", "", event.SeverityInfo, ""},
		{"09:03", "Alert FIRED: High5xx", "wallet-service", event.SeverityCritical, "09:08"},
		{"09:08", "Alert RESOLVED: High5xx", "wallet-service", event.SeverityInfo, ""},
		{"09:12", "Alert FIRED: High5xx", "wallet-service", event.SeverityCritical, ""}, // still firing
		{"09:20", "Alert FIRED: SlowCheckout", "storefront", event.SeverityWarning, "09:22"},
		{"09:22", "Alert RESOLVED: SlowCheckout", "storefront", event.SeverityInfo, ""},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("events =\n%v\nwant\n%v", got, want)
	}

	// The same alert keeps the same fingerprint across runs, with distinct IDs.
	var fired []event.Event
	for _, e := range events {
		if e.Title == "Alert FIRED: High5xx" {
			fired = append(fired, e)
		}
	}
	if len(fired) != 2 || fired[0].Attrs["fingerprint"] != fired[1].Attrs["fingerprint"] || fired[0].ID == fired[1].ID {
		t.Errorf("High5xx FIRED events = %+v", fired)
	}
}

// TestAlertsWindowEndsLater: an alert firing now stays firing when the window
// ends in the future, and a window that has not begun asks nothing.
func TestAlertsWindowEndsLater(t *testing.T) {
	f, srv := newFake(t)
	now := t0.Add(30*time.Minute + 20*time.Second)
	f.results[alertsQuery] = func(_, end time.Time, step time.Duration) string {
		if want := t0.Add(30 * time.Minute); !end.Equal(want) {
			t.Errorf("query ends at %v, want %v", end, want)
		}
		return matrix(seriesJSON{map[string]string{"alertname": "High5xx"}, every(t0.Add(5*time.Minute), end, step, "1")})
	}
	c := newClient(t, srv, func(o *Options) { o.Now = func() time.Time { return now } })
	events, _, err := c.Alerts(context.Background(), event.Window{From: t0, To: t0.Add(2 * time.Hour)})
	if err != nil || len(events) != 1 || events[0].Title != "Alert FIRED: High5xx" || events[0].End != nil {
		t.Errorf("events %+v, err %v; want one alert that is still firing", events, err)
	}
	before := len(f.reqs)
	events, _, err = c.Alerts(context.Background(), event.Window{From: t0.Add(time.Hour), To: t0.Add(2 * time.Hour)})
	if err != nil || len(events) != 0 || len(f.reqs) != before {
		t.Errorf("future window: events %v, err %v, %d requests", events, err, len(f.reqs)-before)
	}
}

func TestAlertsUnnamedAndQueryError(t *testing.T) {
	f, srv := newFake(t)
	f.results[alertsQuery] = func(_, _ time.Time, _ time.Duration) string {
		return matrix(seriesJSON{map[string]string{"alertstate": "firing"}, map[time.Time]string{t0.Add(5 * time.Minute): "1"}})
	}
	events, _, err := newClient(t, srv, nil).Alerts(context.Background(), event.Window{From: t0, To: t0.Add(10 * time.Minute)})
	if err != nil || len(events) != 2 || events[0].Title != "Alert FIRED: unnamed alert" {
		t.Fatalf("events %v, err %v", events, err)
	}

	f.status, f.body = 500, ""
	if _, _, err := newClient(t, srv, nil).Alerts(context.Background(), event.Window{From: t0, To: t0.Add(10 * time.Minute)}); err == nil || !strings.Contains(err.Error(), "alerts query") {
		t.Errorf("err = %v", err)
	}
}

func TestCollector(t *testing.T) {
	f, srv := newFake(t)
	f.results[alertsQuery] = func(_, _ time.Time, _ time.Duration) string {
		b := `{"status":"success","warnings":["PromQL info: \u0007rule evaluated slowly"],` +
			`"data":{"resultType":"matrix","result":[{"metric":{"alertname":"A"},"values":[[` +
			strconv.FormatInt(t0.Add(5*time.Minute).Unix(), 10) + `,"1"]]}]}}`
		return b
	}
	c, err := New(Options{URL: srv.URL}, true, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if c.Name() != Source || c.Client() == nil {
		t.Fatalf("Name %q, Client %v", c.Name(), c.Client())
	}
	events, err := c.Collect(context.Background(), event.Window{From: t0, To: t0.Add(10 * time.Minute)})
	if err != nil || len(events) != 2 {
		t.Fatalf("events %d, err %v", len(events), err)
	}
	if w := c.Warnings(); len(w) != 1 || w[0] != "PromQL info: rule evaluated slowly" {
		t.Errorf("warnings = %q, want the cleaned server warning", w)
	}

	off, err := New(Options{URL: srv.URL}, false, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	before := len(f.reqs)
	if events, err := off.Collect(context.Background(), event.Window{From: t0, To: t0.Add(10 * time.Minute)}); err != nil || events != nil || len(f.reqs) != before {
		t.Errorf("alerts off: events %v, err %v, requests %d", events, err, len(f.reqs)-before)
	}
	if _, err := New(Options{}, true, nil); err == nil {
		t.Error("New accepted an empty URL")
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{5 * time.Minute: "5m", time.Hour: "60m", 90 * time.Second: "90s", 1500 * time.Millisecond: "2s"} {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestToCount(t *testing.T) {
	for v, want := range map[float64]int{-2: 0, 0: 0, 0.4: 0, 0.5: 1, 1e12: 1<<31 - 1} {
		if got := toCount(v); got != want {
			t.Errorf("toCount(%v) = %d, want %d", v, got, want)
		}
	}
}

// TestTrafficBucketsKeepsAllZeroBuckets: Prometheus fills no gaps, so a
// bucket where every series is 0 is an observed quiet period (a small app at
// night), not missing data, and is kept as zeros (ADR-0019 decision 1 is for
// gap-filling sources only).
func TestTrafficBucketsKeepsAllZeroBuckets(t *testing.T) {
	f, srv := newFake(t)
	step := 5 * time.Minute
	win := event.Window{From: t0, To: t0.Add(10 * time.Minute)} // buckets 09:00, 09:05
	f.results["sum by (job) (increase(http_server_request_duration_seconds_count[5m]))"] = func(start, _ time.Time, _ time.Duration) string {
		return matrix(
			seriesJSON{map[string]string{"job": "storefront"}, map[time.Time]string{start: "0", start.Add(step): "4"}},
			seriesJSON{map[string]string{"job": "orders"}, map[time.Time]string{start: "0", start.Add(step): "0"}},
		)
	}
	got, _, err := newClient(t, srv, nil).TrafficBuckets(context.Background(), win, step)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]collector.TrafficBucket{
		"storefront": {{Start: t0, Requests: 0}, {Start: t0.Add(step), Requests: 4}},
		"orders":     {{Start: t0, Requests: 0}, {Start: t0.Add(step), Requests: 0}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("buckets =\n%v\nwant\n%v", got, want)
	}
}
