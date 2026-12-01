package statuspage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

var _ collector.Collector = (*Collector)(nil)

var t0 = time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)

// A Statuspage answer in the real shape (trimmed): three incidents, one in
// the window and resolved, one still open, one long before the window.
const incidentsJSON = `{
 "page": {"id": "x", "name": "mockpay"},
 "incidents": [
  {"id": "inc2", "name": "Payments API errors", "status": "investigating", "impact": "major",
   "created_at": "2026-11-26T09:12:00.000Z", "started_at": "2026-11-26T09:10:00.000Z", "resolved_at": null,
   "shortlink": "https://stspg.io/abc", "components": [{"name": "Payments API"}]},
  {"id": "inc1", "name": "Degraded\u0007 dashboard", "status": "resolved", "impact": "minor",
   "created_at": "2026-11-26T08:50:00.000Z", "started_at": null, "resolved_at": "2026-11-26T09:05:00.000Z",
   "shortlink": "javascript:alert(1)", "components": [{"name": "Dashboard"}]},
  {"id": "inc0", "name": "Old", "status": "resolved", "impact": "critical",
   "created_at": "2026-11-20T09:00:00.000Z", "resolved_at": "2026-11-20T10:00:00.000Z", "components": []}
 ]
}`

func serve(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v2/incidents.json" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCollect(t *testing.T) {
	srv := serve(t, 200, incidentsJSON)
	c, err := New([]Page{{Provider: "mockpay", URL: srv.URL + "/", Hosts: []string{" API.mockpay.example "}, Components: []string{"payments api"}}}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if c.Name() != Source {
		t.Errorf("Name() = %q", c.Name())
	}
	events, err := c.Collect(context.Background(), event.Window{From: t0, To: t0.Add(30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2 (the old incident is outside the window)", len(events))
	}
	got := map[string]event.Event{}
	for _, e := range events {
		if err := e.Validate(); err != nil {
			t.Errorf("invalid event %q: %v", e.ID, err)
		}
		got[e.ID] = e
	}

	open := got["statuspage:mockpay:inc2"]
	if open.Kind != event.KindExternal || open.Title != "mockpay status: Payments API errors (major)" ||
		!open.Time.Equal(t0.Add(10*time.Minute)) || open.End != nil || open.Severity != event.SeverityCritical ||
		open.Link != "https://stspg.io/abc" {
		t.Errorf("open incident = %+v", open)
	}
	if a := open.Attrs; a[AttrRelevant] != "true" || a[AttrHosts] != "api.mockpay.example" || a[AttrComponents] != "Payments API" || a[AttrStatus] != "investigating" {
		t.Errorf("open incident attrs = %v", a)
	}

	// Started before the window and resolved inside it: kept. created_at is
	// the start when started_at is missing; a control character is cleaned;
	// a non-http link is dropped; another component is not evidence.
	done := got["statuspage:mockpay:inc1"]
	if done.Title != "mockpay status: Degraded dashboard (minor)" || !done.Time.Equal(t0.Add(-10*time.Minute)) ||
		done.End == nil || !done.End.Equal(t0.Add(5*time.Minute)) || done.Link != "" || done.Severity != event.SeverityWarning {
		t.Errorf("resolved incident = %+v", done)
	}
	if done.Attrs[AttrRelevant] != "false" {
		t.Errorf("a Dashboard incident must not be evidence when only Payments API is listed")
	}
	if w := c.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %v", w)
	}
}

func TestCollectFailuresAndOtherPages(t *testing.T) {
	ok := serve(t, 200, incidentsJSON)
	down := serve(t, 503, "")
	garbage := serve(t, 200, "{")
	c, err := New([]Page{
		{Provider: "mockpay", URL: ok.URL},
		{Provider: "smsco", URL: down.URL},
		{Provider: "mailco", URL: garbage.URL},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	events, err := c.Collect(context.Background(), event.Window{From: t0, To: t0.Add(30 * time.Minute)})
	if len(events) != 2 {
		t.Errorf("events = %d, want the 2 from the page that worked", len(events))
	}
	if err == nil || !strings.Contains(err.Error(), "smsco: GET /api/v2/incidents.json: HTTP 503") || !strings.Contains(err.Error(), "mailco: decode incidents") {
		t.Errorf("err = %v, want both failed pages named", err)
	}
}

func TestTruncatedHistoryWarning(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"incidents":[`)
	for i := range pageSize {
		if i > 0 {
			b.WriteString(",")
		}
		start := t0.Add(time.Duration(10+i) * time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&b, `{"id":"i%d","name":"n","impact":"none","created_at":%q,"resolved_at":%q}`, i, start, start)
	}
	b.WriteString(`]}`)
	srv := serve(t, 200, b.String())
	c, _ := New([]Page{{Provider: "busy", URL: srv.URL}}, srv.Client())
	if _, err := c.Collect(context.Background(), event.Window{From: t0, To: t0.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if w := c.Warnings(); len(w) != 1 || !strings.Contains(w[0], "busy: the status page lists only incidents since 2026-11-26T09:10:00Z") {
		t.Errorf("warnings = %v", w)
	}
}

func TestNewValidates(t *testing.T) {
	for _, p := range []Page{
		{Provider: "x", URL: "ftp://status.example"},
		{Provider: "x", URL: "https://user:pw@status.example"},
		{Provider: " ", URL: "https://status.example"},
	} {
		if _, err := New([]Page{p}, nil); err == nil {
			t.Errorf("New(%+v) accepted", p)
		}
	}
}

func TestRelevantAndSeverity(t *testing.T) {
	if relevant("none", nil, nil) || relevant("", nil, nil) || !relevant("minor", nil, nil) {
		t.Error("impact rule")
	}
	if relevant("major", []string{"Dashboard"}, []string{"API"}) || !relevant("major", []string{"API"}, []string{" api "}) {
		t.Error("component rule")
	}
	for impact, want := range map[string]event.Severity{"critical": event.SeverityCritical, "major": event.SeverityCritical, "minor": event.SeverityWarning, "none": event.SeverityInfo, "": event.SeverityInfo} {
		if got := severity(impact); got != want {
			t.Errorf("severity(%q) = %s, want %s", impact, got, want)
		}
	}
	if orUnknown("") != "unknown impact" {
		t.Error("orUnknown")
	}
}

func TestCollectCancelled(t *testing.T) {
	srv := serve(t, 200, incidentsJSON)
	c, _ := New([]Page{{Provider: "mockpay", URL: srv.URL}}, srv.Client())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Collect(ctx, event.Window{From: t0, To: t0.Add(time.Hour)}); err == nil {
		t.Error("cancelled context gave no error")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(incidentsJSON))
	f.Add([]byte(`{"incidents":[{"id":"x","created_at":"2026-11-26T09:00:00Z","resolved_at":"2020-01-01T00:00:00Z"}]}`))
	f.Add([]byte(`{"incidents":null}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, body []byte) {
		events, _, _, err := decode(body, Page{Provider: "p"}, event.Window{From: t0, To: t0.Add(time.Hour)})
		if err != nil {
			return
		}
		for _, e := range events {
			if err := e.Validate(); err != nil {
				t.Fatalf("invalid event from %q: %v", body, err)
			}
		}
	})
}
