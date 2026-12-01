package prometheus

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
)

// recorded is one answer captured from the lab's Prometheus (see
// testdata/README.md), with the exact form the client must send for it.
type recorded struct {
	file                    string
	query, start, end, step string
}

// replay serves recorded answers and fails the test on any request that does
// not match one exactly, so a change in how the client builds its queries
// cannot pass against stale recordings.
func replay(t *testing.T, recs ...recorded) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f := r.PostForm
		for _, rec := range recs {
			if f.Get("query") == rec.query && f.Get("start") == rec.start && f.Get("end") == rec.end && f.Get("step") == rec.step {
				body, err := os.ReadFile(filepath.Join("testdata", rec.file))
				if err != nil {
					t.Errorf("read %s: %v", rec.file, err)
				}
				_, _ = w.Write(body)
				return
			}
		}
		t.Errorf("no recording for query=%q start=%s end=%s step=%s", f.Get("query"), f.Get("start"), f.Get("end"), f.Get("step"))
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var labDay = func(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }

func TestLabS2Alerts(t *testing.T) {
	srv := replay(t, recorded{"lab-s2-alerts.json", alertsQuery, "1796120940", "1796122200", "60"})
	events, _, err := newClient(t, srv, nil).Alerts(context.Background(), event.Window{From: labDay(10, 30), To: labDay(10, 50)})
	if err != nil {
		t.Fatal(err)
	}
	// Four alert instances fired at 10:34 (about 2.5 minutes after the
	// outage began at 10:31:43) and resolved at 10:42.
	fired, resolved := map[string]bool{}, 0
	for _, e := range events {
		if err := e.Validate(); err != nil {
			t.Errorf("invalid event %q: %v", e.ID, err)
		}
		switch e.Attrs["state"] {
		case "firing":
			if !e.Time.Equal(labDay(10, 34)) || e.End == nil || !e.End.Equal(labDay(10, 42)) {
				t.Errorf("%s: fired %v, end %v; want 10:34 to 10:42", e.Title, e.Time, e.End)
			}
			fired[e.Service+" "+e.Title] = true
		case "resolved":
			if !e.Time.Equal(labDay(10, 42)) {
				t.Errorf("%s resolved at %v, want 10:42", e.Title, e.Time)
			}
			resolved++
		}
	}
	want := []string{
		"orders-service Alert FIRED: LabServiceErrorRateHigh",
		"storefront Alert FIRED: LabServiceErrorRateHigh",
		"wallet-service Alert FIRED: LabServiceErrorRateHigh",
		"storefront Alert FIRED: StorefrontCheckoutSlow",
	}
	for _, w := range want {
		if !fired[w] {
			t.Errorf("missing %q; got %v", w, fired)
		}
	}
	if len(fired) != 4 || resolved != 4 {
		t.Errorf("fired %d, resolved %d; want 4 and 4", len(fired), resolved)
	}
}

func TestLabS2Traffic(t *testing.T) {
	requests, errorsExpr := DefaultQueries(DefaultServiceLabel)
	q := func(expr string) string { return strings.ReplaceAll(expr, BucketPlaceholder, "5m") }
	srv := replay(t,
		recorded{"lab-s2-requests.json", q(requests), "1796121000", "1796121600", "300"},
		recorded{"lab-s2-errors.json", q(errorsExpr), "1796121000", "1796121600", "300"},
	)
	got, warns, err := newClient(t, srv, nil).TrafficBuckets(context.Background(),
		event.Window{From: labDay(10, 25), To: labDay(10, 40)}, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v", warns)
	}
	// The 10:25 bucket has no data (Prometheus started at 10:28); the
	// outage shows as most requests failing at 10:30, fewer at 10:35.
	want := map[string]string{
		"storefront":     "[{10:30 598 392} {10:35 574 207}]",
		"orders-service": "[{10:30 582 385} {10:35 582 201}]",
		"wallet-service": "[{10:30 577 390} {10:35 582 192}]",
	}
	if len(got) != len(want) {
		t.Errorf("services = %d, want %d", len(got), len(want))
	}
	for svc, w := range want {
		var s []string
		for _, b := range got[svc] {
			s = append(s, fmt.Sprintf("{%s %d %d}", b.Start.Format("15:04"), b.Requests, b.Errors))
		}
		if g := fmt.Sprint(s); g != w {
			t.Errorf("%s = %s, want %s", svc, g, w)
		}
	}
}
