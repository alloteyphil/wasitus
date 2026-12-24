package loki

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/alloteyphil/wasitus/internal/event"
)

// Compile-time checks that the types fit the analysis and the runner.
var (
	_ collector.LogsOnlySource = (*Client)(nil)
	_ collector.Collector      = (*Collector)(nil)
)

var (
	t0  = time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	win = event.Window{From: t0, To: t0.Add(time.Hour)}
	ctx = context.Background()
)

// fakeLoki holds logs of one stream and answers query_range the way Loki
// 3.7.11 does: start inclusive, end exclusive, oldest first, and an error for
// a limit above its own.
type fakeLoki struct {
	times    []int64
	line     string
	maxLimit int

	mu       sync.Mutex
	requests int
}

func (f *fakeLoki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests++
	f.mu.Unlock()
	q := r.URL.Query()
	num := func(k string) int64 { n, _ := strconv.ParseInt(q.Get(k), 10, 64); return n }
	start, end, limit := num("start"), num("end"), int(num("limit"))
	if limit > f.maxLimit {
		http.Error(w, fmt.Sprintf("max entries limit per query exceeded, limit > max_entries_limit_per_query (%d > %d)", limit, f.maxLimit), http.StatusBadRequest)
		return
	}
	values := [][2]string{}
	for i, ns := range f.times {
		if ns >= start && ns < end && len(values) < limit {
			values = append(values, [2]string{strconv.FormatInt(ns, 10), fmt.Sprintf("%s %d", f.line, i)})
		}
	}
	_, _ = fmt.Fprint(w, streams(stream{map[string]string{"service_name": "orders-service"}, values}))
}

type stream struct {
	Labels map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

func streams(ss ...stream) string {
	b, _ := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": ss}})
	return string(b)
}

func newClient(t *testing.T, h http.Handler, opts Options) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	opts.URL = srv.URL + opts.URL
	c, err := NewClient(opts, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestNewClientValidates(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts Options
		want string // "" when valid
	}{
		{"minimal", Options{URL: "http://localhost:3100"}, ""},
		{"basic auth", Options{URL: "https://loki.test/", BasicUser: "u", BasicPassword: "p"}, ""},
		{"no URL", Options{}, "must be an http or https URL"},
		{"other scheme", Options{URL: "ftp://loki.test"}, "must be an http or https URL"},
		{"two kinds of auth", Options{URL: "http://loki.test", BearerToken: "t", BasicUser: "u"}, "not both"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.opts, nil)
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestRequest(t *testing.T) {
	for _, tt := range []struct {
		name          string
		opts          Options
		path, query   string
		auth, tenant  string
		service, peer string
	}{
		{name: "defaults", path: "/loki/api/v1/query_range", query: DefaultQuery, service: "a"},
		{name: "everything set", opts: Options{URL: "/logs/", Tenant: "team-a", BearerToken: "tok",
			Query: `{app="x"}`, ServiceLabel: "k8s.app", PeerField: "peer.service"},
			path: "/logs/loki/api/v1/query_range", query: `{app="x"}`, auth: "Bearer tok", tenant: "team-a", service: "b", peer: "mockpay"},
		{name: "basic auth", opts: Options{BasicUser: "u", BasicPassword: "p"},
			path: "/loki/api/v1/query_range", query: DefaultQuery, auth: "Basic dTpw", service: "a"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != tt.path || q.Get("query") != tt.query {
					t.Errorf("%s %s query %q", r.Method, r.URL.Path, q.Get("query"))
				}
				if q.Get("direction") != "forward" || q.Get("limit") != "5000" ||
					q.Get("start") != strconv.FormatInt(win.From.UnixNano(), 10) || q.Get("end") != strconv.FormatInt(win.To.UnixNano()+1, 10) {
					t.Errorf("parameters %v", q)
				}
				if a, o := r.Header.Get("Authorization"), r.Header.Get("X-Scope-OrgID"); a != tt.auth || o != tt.tenant {
					t.Errorf("auth %q tenant %q", a, o)
				}
				labels := map[string]string{"service_name": "a", "k8s_app": "b", "peer_service": "mockpay"}
				_, _ = fmt.Fprint(w, streams(stream{labels, [][2]string{{strconv.FormatInt(t0.UnixNano(), 10), "boom"}}}))
			}), tt.opts)
			got, warns, err := c.ErrorSamples(ctx, win)
			if err != nil || len(warns) > 0 || len(got) != 1 {
				t.Fatalf("got %v, %v, %v", got, warns, err)
			}
			if got[0].Service != tt.service || got[0].Peer != tt.peer {
				t.Errorf("service %q peer %q, want %q %q", got[0].Service, got[0].Peer, tt.service, tt.peer)
			}
		})
	}
}

func TestErrorAnswers(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		body   string
		want   string
		is     error
		fatal  bool
	}{
		{"no tenant", 401, "no org id\n", "the tenant if this Loki has several (no org id)", ErrUnauthorized, true},
		{"bad token", 401, "", "check the Loki credentials", ErrUnauthorized, true},
		{"forbidden", 403, `{"message":"not allowed"}`, "(not allowed)", ErrForbidden, true},
		{"bad query", 400, "parse error at line 1, col 2: syntax error\n", "HTTP 400: parse error at line 1", nil, false},
		{"window too long", 400, "the query time range exceeds the limit (query length: 960h0m0s, limit: 30d1h)", "limit: 30d1h", nil, false},
		{"JSON error", 500, `{"status":"error","error":"ring empty"}`, "HTTP 500: ring empty", nil, false},
		{"HTML page", 502, "<html><body>secret page</body></html>", "HTTP 502: Bad Gateway", nil, false},
		{"empty", 503, "", "HTTP 503: Service Unavailable", nil, false},
		{"not JSON", 200, "hello", "decode response", nil, false},
		{"not a success", 200, `{"status":"error"}`, `status "error"`, nil, false},
		{"streams of the wrong shape", 200, `{"status":"success","data":{"resultType":"streams","result":{}}}`, "decode streams", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newClient(t, answer(tt.status, tt.body), Options{})
			got, _, err := c.ErrorSamples(ctx, win)
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "GET /loki/api/v1/query_range") {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if len(got) != 0 || tt.is != nil && !errors.Is(err, tt.is) || IsFatal(err) != tt.fatal || strings.Contains(err.Error(), "secret") {
				t.Errorf("samples %v, err %v, fatal %v", got, err, IsFatal(err))
			}
		})
	}
}

// TestPaging reads more logs than one request may return. Every log must come
// back once.
func TestPaging(t *testing.T) {
	spread := func(n int, over time.Duration) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = t0.UnixNano() + int64(i)*int64(over)/int64(max(n-1, 1))
		}
		return out
	}
	for _, tt := range []struct {
		name       string
		times      []int64
		page       int // the client's first page limit
		serverMax  int
		maxBody    int64
		requests   int // 0: not checked
		incomplete bool
	}{
		{name: "none", page: 10, serverMax: 10, requests: 1},
		{name: "both ends of the window count", times: spread(2, time.Hour), page: 10, serverMax: 10, requests: 1},
		{name: "a page that is not full", times: spread(9, time.Hour), page: 10, serverMax: 10, requests: 1},
		{name: "a full page is split", times: spread(10, time.Hour), page: 10, serverMax: 10, requests: 3},
		{name: "several levels", times: spread(150, time.Hour), page: 10, serverMax: 10},
		{name: "a burst in one second", times: spread(60, time.Second), page: 10, serverMax: 10},
		{name: "the server allows fewer", times: spread(2500, time.Hour), page: 5000, serverMax: 1000},
		{name: "too large to read", times: spread(200, time.Hour), page: 5000, serverMax: 5000, maxBody: 4000},
		{name: "more than the budget", times: spread(2000, time.Hour), page: 10, serverMax: 10, incomplete: true},
		{name: "more in one nanosecond than a page", times: slices.Repeat([]int64{t0.UnixNano()}, 20), page: 10, serverMax: 10, incomplete: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeLoki{times: tt.times, line: "failed", maxLimit: tt.serverMax}
			c := newClient(t, f, Options{})
			c.pageLimit = tt.page
			if tt.maxBody > 0 {
				c.maxBody = tt.maxBody
			}
			got, warns, err := c.ErrorSamples(ctx, win)
			if f.requests > maxPages || tt.requests > 0 && f.requests != tt.requests {
				t.Errorf("%d requests, want %d (at most %d)", f.requests, tt.requests, maxPages)
			}
			seen := map[string]bool{}
			for _, s := range got {
				if seen[s.Message] {
					t.Errorf("%q read twice", s.Message)
				}
				seen[s.Message] = true
			}
			if tt.incomplete {
				if !errors.Is(err, collector.ErrTruncated) || len(warns) != 1 || len(got) == 0 {
					t.Fatalf("%d samples, warnings %q, err %v; want some samples and ErrTruncated", len(got), warns, err)
				}
				// What was read must not be only the start of the window.
				if last := got[len(got)-1].Time; tt.times[len(tt.times)-1] > t0.UnixNano() && last.Before(t0.Add(45*time.Minute)) {
					t.Errorf("the last sample is at %v", last)
				}
				return
			}
			if err != nil || len(warns) > 0 || len(got) != len(tt.times) {
				t.Errorf("%d samples, warnings %q, err %v; want %d", len(got), warns, err, len(tt.times))
			}
		})
	}
}

// TestPagingErrors: samples read before an error come back with it.
func TestPagingErrors(t *testing.T) {
	t.Run("a later page fails", func(t *testing.T) {
		f := &fakeLoki{line: "x", maxLimit: 10}
		for _, m := range []time.Duration{0, 20, 40} {
			f.times = append(f.times, t0.Add(m*time.Minute).UnixNano())
		}
		c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f.requests == 2 {
				http.Error(w, "too many outstanding requests", http.StatusTooManyRequests)
				return
			}
			f.ServeHTTP(w, r)
		}), Options{})
		c.pageLimit = 3
		got, _, err := c.ErrorSamples(ctx, win)
		if len(got) != 2 || err == nil || !strings.Contains(err.Error(), "HTTP 429: too many outstanding requests") || IsFatal(err) {
			t.Errorf("%d samples, err %v", len(got), err)
		}
	})
	t.Run("one huge log", func(t *testing.T) {
		f := &fakeLoki{times: []int64{t0.UnixNano()}, line: strings.Repeat("x", 2000), maxLimit: 5000}
		c := newClient(t, f, Options{})
		c.maxBody = 1000
		if _, _, err := c.ErrorSamples(ctx, win); !errors.Is(err, errTooLarge) || f.requests > maxPages {
			t.Errorf("err %v after %d requests", err, f.requests)
		}
	})
	t.Run("the server allows even fewer", func(t *testing.T) {
		f := &fakeLoki{maxLimit: 100}
		_, _, err := newClient(t, f, Options{}).ErrorSamples(ctx, win)
		if err == nil || !strings.Contains(err.Error(), "max_entries_limit_per_query (1000 > 100)") || f.requests != 2 {
			t.Errorf("err %v after %d requests", err, f.requests)
		}
	})
	t.Run("an empty window", func(t *testing.T) {
		f := &fakeLoki{}
		got, _, err := newClient(t, f, Options{}).ErrorSamples(ctx, event.Window{From: win.To, To: win.From})
		if len(got) != 0 || err != nil || f.requests != 0 {
			t.Errorf("%v, %v after %d requests", got, err, f.requests)
		}
	})
}

func TestUnreadableEntriesAndNames(t *testing.T) {
	ns := strconv.FormatInt(t0.UnixNano(), 10)
	body := fmt.Sprintf(`{"status":"success","data":{"resultType":"streams","result":[
		{"stream":{},"values":[["%s","kept"],["x","bad time"],["-1","negative"],["%s"],[%s,"number"],["%s","kept too",{"structuredMetadata":{}}],["1","outside the window"]]}]}}`, ns, ns, ns, ns)
	got, warns, err := newClient(t, answer(200, body), Options{}).ErrorSamples(ctx, win)
	if err != nil || len(got) != 2 || got[0].Message != "kept" || got[1].Message != "kept too" {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := []string{"4 log(s) could not be read and were skipped", "2 error log(s) have no service_name label, so their service is not known"}
	if !slices.Equal(warns, want) {
		t.Errorf("warnings %q, want %q", warns, want)
	}
}

func TestRefusesRedirects(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the credentials left the server") }))
	defer other.Close()
	c := newClient(t, http.RedirectHandler(other.URL, http.StatusFound), Options{BearerToken: "tok"})
	if _, _, err := c.ErrorSamples(ctx, win); err == nil || !strings.Contains(err.Error(), "refusing cross-host redirect") {
		t.Errorf("err = %v", err)
	}
	c = newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.String(), http.StatusFound) }), Options{})
	if _, _, err := c.ErrorSamples(ctx, win); err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Errorf("err = %v", err)
	}
	c, err := NewClient(Options{URL: "https://loki.test"}, &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("mine") }})
	if err != nil {
		t.Fatal(err)
	}
	for to, want := range map[string]string{"http://loki.test/x": "downgrade", "https://loki.test/x": "mine"} {
		req := httptest.NewRequest(http.MethodGet, to, http.NoBody)
		if err := c.http.CheckRedirect(req, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("redirect to %s: %v, want %q", to, err, want)
		}
	}
}

// TestTimeouts: one slow request is not the end of the run; a cancelled run is.
func TestTimeouts(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }), Options{})
	c.http.Timeout = 20 * time.Millisecond
	if _, _, err := c.ErrorSamples(ctx, win); err == nil || IsFatal(err) {
		t.Errorf("slow request: %v, want an error that is not fatal", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := c.ErrorSamples(cancelled, win); !IsFatal(err) {
		t.Errorf("cancelled: %v, want a fatal error", err)
	}
}

func TestSample(t *testing.T) {
	deep := strings.Repeat(`{"a":`, 20) + `"x"` + strings.Repeat("}", 20)
	for _, tt := range []struct {
		name   string
		line   string
		labels map[string]string
		want   collector.ErrorSample // Message, ExceptionType, HTTPStatus, TraceID, Peer
	}{
		{"plain text", "could not\tsave\n", nil, collector.ErrorSample{Message: "could not save"}},
		{"OTLP exception", "request failed", map[string]string{"exception_message": "boom", "exception_type": "*app.Error", "trace_id": "t1"},
			collector.ErrorSample{Message: "request failed: boom", ExceptionType: "*app.Error", TraceID: "t1"}},
		{"detail already in the line", "failed: boom", map[string]string{"error": "boom"}, collector.ErrorSample{Message: "failed: boom"}},
		{"empty line", "", map[string]string{"error": "boom"}, collector.ErrorSample{Message: "boom"}},
		{"JSON", `{"msg":"failed","error":"boom","http.status_code":503,"peer":{"service":"mockpay"}}`, nil,
			collector.ErrorSample{Message: "failed: boom", HTTPStatus: 503, Peer: "mockpay"}},
		{"JSON with an error object", `{"message":"failed","err":{"type":"TypeError","message":"boom"}}`, nil,
			collector.ErrorSample{Message: "failed: boom", ExceptionType: "TypeError"}},
		{"JSON with only an error", `{"error":"boom"}`, nil, collector.ErrorSample{Message: "boom"}},
		{"JSON with no message", `{"code":7}`, nil, collector.ErrorSample{Message: `{"code":7}`}},
		{"a label wins over a line's field", `{"msg":"m","error":"line"}`, map[string]string{"error": "label"}, collector.ErrorSample{Message: "m: label"}},
		{"not quite JSON", `{"msg":"a"} trailing`, nil, collector.ErrorSample{Message: `{"msg":"a"} trailing`}},
		{"two objects", `{"msg":"a"}{"msg":"b"}`, nil, collector.ErrorSample{Message: `{"msg":"a"}{"msg":"b"}`}},
		{"nested too deep", deep, nil, collector.ErrorSample{Message: deep}},
		{"a status that is none", "x", map[string]string{"http_status_code": "99999"}, collector.ErrorSample{Message: "x"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewClient(Options{URL: "http://loki.test", PeerField: "peer_service"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := c.sample(entry{time: t0, line: tt.line, labels: tt.labels})
			if got.Signal != "logs" || got.Outbound || !got.Time.Equal(t0) {
				t.Errorf("got %+v", got)
			}
			if got.Message != tt.want.Message || got.ExceptionType != tt.want.ExceptionType || got.HTTPStatus != tt.want.HTTPStatus ||
				got.TraceID != tt.want.TraceID || got.Peer != tt.want.Peer {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// TestJSONFieldNamesCollide: two fields that get the same name give the same
// value every time, whatever order the map is read in.
func TestJSONFieldNamesCollide(t *testing.T) {
	for range 50 {
		got := jsonFields(`{"a_b":"2","a.b":"1","a":{"b":"0"},"list":[1],"none":null,"yes":true}`)
		if len(got) != 2 || got["a_b"] != "0" || got["yes"] != "true" {
			t.Fatalf("got %v", got)
		}
	}
}
