package loki

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
)

// recordedQuery selects the services formats.json was pushed for.
const recordedQuery = `{service_name=~".+-svc|team/.+"} | detected_level=~"error|critical|fatal"`

func recordedWindow(from, to string) event.Window {
	at := func(s string) time.Time {
		v, err := time.Parse(time.TimeOnly, s)
		if err != nil {
			panic(err)
		}
		return time.Date(2026, 12, 24, v.Hour(), v.Minute(), v.Second(), 0, time.UTC)
	}
	return event.Window{From: at(from), To: at(to)}
}

// replay serves one recorded answer and fails the test on any request but the
// one it was recorded for, so a change in how the client asks cannot pass
// against a stale recording.
func replay(t *testing.T, file, query string, w event.Window) http.Handler {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("query") != query || q.Get("start") != strconv.FormatInt(w.From.UnixNano(), 10) ||
			q.Get("end") != strconv.FormatInt(w.To.UnixNano()+1, 10) || q.Get("limit") != "5000" || q.Get("direction") != "forward" {
			t.Errorf("no recording for %v", q)
		}
		_, _ = rw.Write(body)
	})
}

// TestLabScenarios reads the lab's own logs, as Loki returned them, and
// classifies them: what a provider outage and a suspended account look like
// with and without the field that says who was called (ADR-0024).
func TestLabScenarios(t *testing.T) {
	rules, err := fingerprint.LoadRules(nil, fingerprint.Options{InternalHosts: []string{"storefront", "orders-service", "wallet-service"}})
	if err != nil {
		t.Fatal(err)
	}
	outage, suspended := recordedWindow("01:15:51", "01:15:55"), recordedWindow("01:16:01", "01:16:05")
	for _, tt := range []struct {
		name, file, peerField string
		win                   event.Window
		samples               int // over three services
		class                 fingerprint.Class
		count, maybeProvider  int
	}{
		// 3 of the 33 are timeouts that name mockpay's address in this
		// recording, 127.0.0.1, which counts as ours.
		{"S2", "lab-s2-errors.json", "", outage, 33, fingerprint.ClassCode, 33, 30},
		{"S2 with peer_field", "lab-s2-errors.json", "payment.provider", outage, 33, fingerprint.ClassDependency, 30, 0},
		{"S3", "lab-s3-errors.json", "", suspended, 36, fingerprint.ClassAccount, 36, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newClient(t, replay(t, tt.file, DefaultQuery, tt.win), Options{PeerField: tt.peerField})
			got, warns, err := c.ErrorSamples(ctx, tt.win)
			if err != nil || len(warns) > 0 || len(got) != tt.samples {
				t.Fatalf("%d samples, warnings %q, err %v; want %d", len(got), warns, err, tt.samples)
			}
			services := map[string]int{}
			in := make([]fingerprint.Sample, len(got))
			for i, s := range got {
				services[s.Service]++
				if s.TraceID == "" || s.SpanID == "" || s.ExceptionType == "" || !strings.HasPrefix(s.Message, "request failed: ") {
					t.Errorf("sample %+v", s)
				}
				in[i] = fingerprint.Sample{Time: s.Time, Service: s.Service, HTTPStatus: s.HTTPStatus,
					ExceptionType: s.ExceptionType, Message: s.Message, Peer: s.Peer, Attrs: s.Attrs}
			}
			for _, svc := range []string{"storefront", "orders-service", "wallet-service"} {
				if services[svc] != tt.samples/3 {
					t.Errorf("services %v, want %d each", services, tt.samples/3)
				}
			}
			r := rules.Group(in)
			n := 0
			for _, g := range r.Groups {
				if g.Class == tt.class {
					n += g.Count
				}
			}
			if n != tt.count || r.MaybeProvider != tt.maybeProvider {
				t.Errorf("%d %s and %d that may be a provider's, want %d and %d", n, tt.class, r.MaybeProvider, tt.count, tt.maybeProvider)
			}
		})
	}
}

// TestRecordedFormats: logs pushed as JSON, logfmt and text, as Loki returned
// them.
func TestRecordedFormats(t *testing.T) {
	w := recordedWindow("01:16:30", "01:16:31")
	c := newClient(t, replay(t, "formats.json", recordedQuery, w), Options{Query: recordedQuery, PeerField: "peer.service"})
	got, warns, err := c.ErrorSamples(ctx, w)
	if err != nil || len(warns) > 0 {
		t.Fatalf("warnings %q, err %v", warns, err)
	}
	want := []string{
		"json-svc|charge failed: dial tcp: connection refused|mockpay||502",
		"json-svc|out of disk|||0",
		"json-svc|x is undefined||TypeError|0",
		"text-svc|2026-12-24 ERROR could not save order: timeout|||0",
		`text-svc|level=error msg="boom" err="nil map"|||0`,
		"team/worker|level=fatal msg=dead|||0",
		"meta-svc|plain failure|Acme Payments||0",
		"same-svc|ERROR a|||0",
		"same-svc|ERROR b|||0",
	}
	if len(got) != len(want) {
		t.Fatalf("%d samples, want %d", len(got), len(want))
	}
	for i, s := range got {
		if g := strings.Join([]string{s.Service, s.Message, s.Peer, s.ExceptionType, strconv.Itoa(s.HTTPStatus)}, "|"); g != want[i] {
			t.Errorf("sample %d: got %s, want %s", i, g, want[i])
		}
	}
	if id := got[0].Attrs["order_id"]; id != "12345678901234567890" {
		t.Errorf("order_id %q lost digits", id)
	}
}

func TestRecordedMetricQuery(t *testing.T) {
	const query = `sum(count_over_time({service_name="wallet-service"}[1m]))`
	w := recordedWindow("01:15:51", "01:15:55")
	_, _, err := newClient(t, replay(t, "metric.json", query, w), Options{Query: query}).ErrorSamples(ctx, w)
	if err == nil || !strings.Contains(err.Error(), `the query returns "matrix", not log lines`) {
		t.Errorf("err = %v", err)
	}
}
