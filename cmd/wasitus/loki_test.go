package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/collector/loki"
	"github.com/alloteyphil/wasitus/internal/event"
)

// fakeLoki answers query_range from logs recorded from a real Loki
// (internal/collector/loki/testdata), keeping only those in the range asked
// for, as Loki does. status, when set, answers every request instead.
type fakeLoki struct {
	t        *testing.T
	file     string // "" has no logs, unless streams does
	streams  []lokiStream
	query    string // the query to expect; "" is the default one
	status   int
	body     string
	requests int
	// unreadBefore, when set, fails every request for an earlier time.
	unreadBefore time.Time
}

// noTrafficSource is in the evidence when nothing could have shown a surge.
const noTrafficSource = "no traffic source is configured, so a traffic surge was not checked"

type lokiStream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

// errorLogs is a stream with one error line every step from from to to.
func errorLogs(labels map[string]string, line string, from, to time.Time, step time.Duration) lokiStream {
	s := lokiStream{Stream: labels}
	for ts := from; ts.Before(to); ts = ts.Add(step) {
		s.Values = append(s.Values, [2]string{strconv.FormatInt(ts.UnixNano(), 10), line})
	}
	return s
}

func (f *fakeLoki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests++
	if f.status != 0 {
		http.Error(w, f.body, f.status)
		return
	}
	q := r.URL.Query()
	if r.URL.Path != "/loki/api/v1/query_range" || q.Get("query") != cmp.Or(f.query, loki.DefaultQuery) {
		f.t.Errorf("unexpected request %s", r.URL)
	}
	var recorded struct {
		Data struct {
			Result []lokiStream `json:"result"`
		} `json:"data"`
	}
	recorded.Data.Result = f.streams
	if f.file != "" {
		data, err := os.ReadFile(filepath.Join("..", "..", "internal", "collector", "loki", "testdata", f.file))
		if err != nil {
			f.t.Error(err)
		}
		if err := json.Unmarshal(data, &recorded); err != nil {
			f.t.Error(err)
		}
	}
	num := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
	if !f.unreadBefore.IsZero() && num(q.Get("start")) < f.unreadBefore.UnixNano() {
		http.Error(w, "ring empty", http.StatusInternalServerError)
		return
	}
	result := []lokiStream{}
	for _, s := range recorded.Data.Result {
		var in [][2]string
		for _, v := range s.Values {
			if ns := num(v[0]); ns >= num(q.Get("start")) && ns < num(q.Get("end")) {
				in = append(in, v)
			}
		}
		if len(in) > 0 {
			result = append(result, lokiStream{s.Stream, in})
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": result}})
}

// lokiConfig is a config that reads f. extra is appended to sources.loki.
func lokiConfig(t *testing.T, f *fakeLoki, extra string) string {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return fmt.Sprintf("timezone: UTC\nlookback: 60m\nsources:\n  loki:\n    url: %s\n%s", srv.URL, extra)
}

// TestScenariosFromLoki is S2 and S3 with Loki as the error source: the logs
// the lab's services wrote, as Loki 3.7.11 returned them, through the CLI. A
// provider's failure must be EXTERNAL or UNKNOWN, never OUR_SIDE, also right
// after a deploy that had nothing to do with it (ADR-0024).
func TestScenariosFromLoki(t *testing.T) {
	const (
		peer   = "    peer_field: payment.provider\n"
		deploy = "- {time: \"2026-12-24T01:14:30Z\", kind: change, service: wallet-service, title: Deployed wallet-service v1.4.1}\n"
	)
	for _, tt := range []struct {
		name, file string
		from, to   string
		extra      string
		deploy     bool
		want       string
		evidence   []string
	}{
		{"S2", "lab-s2-errors.json", "01:15:00", "01:15:58", peer, false, "EXTERNAL / dependency medium",
			[]string{"91% of errors (30/33) classified as dependency", "read from logs only"}},
		{"S2 after a deploy", "lab-s2-errors.json", "01:15:00", "01:15:58", peer, true, "EXTERNAL / dependency medium",
			[]string{`"Deployed wallet-service v1.4.1"`, "was not blamed"}},
		{"S2 without peer_field", "lab-s2-errors.json", "01:15:00", "01:15:58", "", false, "UNKNOWN low",
			[]string{"30 of 33 errors could be a provider's", "sources.loki.peer_field"}},
		{"S2 without peer_field, after a deploy", "lab-s2-errors.json", "01:15:00", "01:15:58", "", true, "UNKNOWN low",
			[]string{"30 of 33 errors could be a provider's", "so no change is blamed"}},
		{"S3", "lab-s3-errors.json", "01:15:58", "01:17:00", "", false, "EXTERNAL / account medium",
			[]string{"100% of errors (36/36) classified as account", "read from logs only"}},
		{"S3 after a deploy", "lab-s3-errors.json", "01:15:58", "01:17:00", "", true, "EXTERNAL / account medium",
			[]string{`"Deployed wallet-service v1.4.1"`, "was not blamed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := lokiConfig(t, &fakeLoki{file: tt.file}, tt.extra) + "  changes_file: changes.yaml\n"
			changes := "[]\n"
			if tt.deploy {
				changes = deploy
			}
			write(t, filepath.Join(dir, "changes.yaml"), changes)
			path, bundlePath := filepath.Join(dir, "wasitus.yaml"), filepath.Join(dir, "bundle.json")
			write(t, path, cfg)

			code, out, errOut := runCLI("timeline", "--config", path, "--from", "2026-12-24T"+tt.from+"Z", "--to", "2026-12-24T"+tt.to+"Z",
				"--format", "json", "--bundle", bundlePath)
			if code != exitOK || errOut != "" {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			var got timelineJSON
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			evidence := strings.Join(got.Verdict.Evidence, "\n")
			if v := got.Verdict.Label + " " + got.Verdict.Confidence; v != tt.want {
				t.Errorf("got %s, want %s\n%s", v, tt.want, evidence)
			}
			for _, want := range tt.evidence {
				if !strings.Contains(evidence, want) {
					t.Errorf("evidence lacks %q:\n%s", want, evidence)
				}
			}
			if !strings.Contains(evidence, noTrafficSource) {
				t.Errorf("evidence does not say that a surge was not checked:\n%s", evidence)
			}
			symptoms := 0
			for _, e := range got.Events {
				if e.Source == loki.Source && e.Kind == event.KindSymptom {
					symptoms++
				}
			}
			if symptoms != 3 {
				t.Errorf("%d symptoms from Loki, want one for each of the 3 services", symptoms)
			}

			// The bundle must give the same verdict without Loki.
			data, err := os.ReadFile(bundlePath)
			if err != nil {
				t.Fatal(err)
			}
			b, err := bundle.Decode(data)
			if err != nil {
				t.Fatal(err)
			}
			if !b.State.NoClientSpans || b.State.ErrorsSourceName != loki.Source || b.ReplayMatches == nil || !*b.ReplayMatches {
				t.Errorf("bundle state %+v, replay matches %v", b.State, b.ReplayMatches)
			}
			code, out, errOut = runCLI("replay", "--format", "json", bundlePath)
			var replayed timelineJSON
			if err := json.Unmarshal([]byte(out), &replayed); err != nil || code != exitOK || errOut != "" {
				t.Fatalf("replay: exit %d, stderr %q, %v", code, errOut, err)
			}
			if r := replayed.Verdict; r.Label != got.Verdict.Label || r.Confidence != got.Verdict.Confidence || !slices.Equal(r.Evidence, got.Verdict.Evidence) {
				t.Errorf("replay gives %+v, the run gave %+v", r, got.Verdict)
			}
		})
	}
}

// TestSurgeFromLoki: Loki has no request counts. Ten times the traffic with ten
// times the usual errors, just after a harmless deploy, must not be blamed on
// the deploy when nothing shows the surge (ADR-0026). A deploy that brings a new
// error is still blamed.
func TestSurgeFromLoki(t *testing.T) {
	from := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	const oldLine = "nil pointer dereference in the charge handler"
	logs := func(line string, from, to time.Time, step time.Duration) lokiStream {
		return errorLogs(map[string]string{"service_name": "wallet-service", "detected_level": "error"}, line, from, to, step)
	}
	usual := logs(oldLine, from.Add(-time.Hour), from, time.Minute)
	surge := []lokiStream{usual, logs(oldLine, from.Add(3*time.Second), from.Add(15*time.Minute), 6*time.Second)}
	newBug := []lokiStream{usual, logs(oldLine, from, from.Add(15*time.Minute), time.Minute),
		logs("index out of range in the refund handler", from.Add(3*time.Second), from.Add(15*time.Minute), 6*time.Second)}
	changes := filepath.Join(t.TempDir(), "changes.yaml")
	write(t, changes, "- {time: \"2026-11-26T08:59:30Z\", kind: change, service: wallet-service, title: Deployed wallet-service v1.4.1}\n")
	surged := &fakePrometheus{base: 600, window: 6000, errBase: 2, errWindow: 20, winFrom: from}
	const older = "150 of 150 errors are of a kind already logged before"

	for _, tt := range []struct {
		name     string
		loki     *fakeLoki
		prom     http.Handler // nil when not configured
		lookback string
		exit     int
		want     string
		evidence string
	}{
		{"prometheus shows the surge", &fakeLoki{streams: surge}, surged, "60m", exitOK, "EXTERNAL / traffic high", "traffic"},
		{"loki alone", &fakeLoki{streams: surge}, nil, "60m", exitOK, "UNKNOWN low", older},
		{"prometheus fails", &fakeLoki{streams: surge}, &fakePrometheus{status: http.StatusInternalServerError}, "60m", exitPartial, "UNKNOWN low", older},
		{"prometheus has no such metric", &fakeLoki{streams: surge}, noSeries, "60m", exitOK, "UNKNOWN low", older},
		{"the lookback cannot be read", &fakeLoki{streams: surge, unreadBefore: from}, nil, "60m", exitPartial, "UNKNOWN low", "these may be older than"},
		{"a short lookback", &fakeLoki{streams: newBug}, nil, "20m", exitOK, "UNKNOWN low", "read from only 19 minutes before"},
		{"the deploy brought a new error, loki alone", &fakeLoki{streams: newBug}, nil, "60m", exitOK, "OUR_SIDE / change medium", noTrafficSource},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := lokiConfig(t, tt.loki, "") + "  changes_file: " + strconv.Quote(changes) + "\n"
			cfg = strings.Replace(cfg, "lookback: 60m", "lookback: "+tt.lookback, 1)
			if tt.prom != nil {
				srv := httptest.NewServer(tt.prom)
				defer srv.Close()
				cfg += "  prometheus:\n    url: " + srv.URL + "\n"
			}
			code, got, errOut := runPrometheusTimeline(t, cfg)
			if code != tt.exit || got.Verdict == nil {
				t.Fatalf("exit %d, want %d, stderr %q", code, tt.exit, errOut)
			}
			evidence := strings.Join(got.Verdict.Evidence, "\n")
			if v := got.Verdict.Label + " " + got.Verdict.Confidence; v != tt.want {
				t.Errorf("got %s, want %s\n%s", v, tt.want, evidence)
			}
			if !strings.Contains(evidence, tt.evidence) || strings.Contains(evidence, noTrafficSource) != (tt.prom == nil) {
				t.Errorf("want %q, and no traffic source: %v, in:\n%s", tt.evidence, tt.prom == nil, evidence)
			}
		})
	}
}

// noSeries is a Prometheus whose queries match nothing.
var noSeries = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
})

// TestLokiQueryAndServiceLabel: a Loki without service_name or level
// detection needs both set.
func TestLokiQueryAndServiceLabel(t *testing.T) {
	from := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	f := &fakeLoki{query: `{env="lab"} |= "ERROR"`, streams: []lokiStream{
		errorLogs(map[string]string{"env": "lab", "app": "checkout"}, "ERROR nil pointer", from.Add(time.Minute), from.Add(2*time.Minute), 5*time.Second),
	}}
	code, got, errOut := runPrometheusTimeline(t, lokiConfig(t, f, "    service_label: app\n    query: '"+f.query+"'\n"))
	if code != exitOK || len(got.Events) != 1 || got.Events[0].Service != "checkout" {
		t.Errorf("exit %d, stderr %q, events %+v; want one, for checkout", code, errOut, got.Events)
	}
}

// TestLokiCannotBeRead: no verdict may be given as if there were no errors,
// and the failure must not read as missing changes.
func TestLokiCannotBeRead(t *testing.T) {
	for _, tt := range []struct {
		name     string
		status   int
		body     string
		want     string
		requests int
	}{
		{"no tenant", http.StatusUnauthorized, "no org id", "the tenant if this Loki has several (no org id)", 1}, // the analysis does not ask again
		{"server error", http.StatusInternalServerError, "ring empty", "HTTP 500: ring empty", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeLoki{status: tt.status, body: tt.body}
			code, got, errOut := runTimelineWindow(t, lokiConfig(t, f, ""), "2026-12-24T01:15:00Z", "2026-12-24T01:16:00Z")
			if code != exitPartial || !strings.Contains(errOut, tt.want) || f.requests != tt.requests {
				t.Errorf("exit %d after %d requests, stderr %q", code, f.requests, errOut)
			}
			if got.Verdict == nil || got.Verdict.Label != "UNKNOWN" {
				t.Fatalf("verdict %+v, want UNKNOWN", got.Verdict)
			}
			ev := strings.Join(got.Verdict.Evidence, "\n")
			if !strings.Contains(ev, "error samples could not be read completely") || strings.Contains(ev, "a change source could not be read") {
				t.Errorf("evidence:\n%s", ev)
			}
		})
	}
}

func TestLokiCredentials(t *testing.T) {
	const window = "2026-12-24T01:15:00Z"
	t.Setenv("TEST_LOKI_SECRET", "s3cret")
	for _, tt := range []struct {
		name, extra, auth, tenant string
	}{
		{"bearer", "    bearer_token_env: TEST_LOKI_SECRET\n    tenant: team-a\n", "Bearer s3cret", "team-a"},
		{"basic", "    basic_auth: {username: u, password_env: TEST_LOKI_SECRET}\n", "Basic dTpzM2NyZXQ=", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeLoki{t: t}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if a, o := r.Header.Get("Authorization"), r.Header.Get("X-Scope-OrgID"); a != tt.auth || o != tt.tenant {
					t.Errorf("auth %q, tenant %q", a, o)
				}
				f.ServeHTTP(w, r)
			}))
			defer srv.Close()
			cfg := "sources:\n  loki:\n    url: " + srv.URL + "\n" + tt.extra
			if code, _, errOut := runTimelineWindow(t, cfg, window, "2026-12-24T01:16:00Z"); code != exitOK || f.requests == 0 {
				t.Errorf("exit %d after %d requests, stderr %q", code, f.requests, errOut)
			}
			// A variable that is named but not set stops the run before any request.
			f.requests = 0
			missing := strings.Replace(cfg, "TEST_LOKI_SECRET", "TEST_LOKI_UNSET", 1)
			code, _, errOut := runTimelineWindow(t, missing, window, "2026-12-24T01:16:00Z")
			if code != exitError || f.requests != 0 || !strings.Contains(errOut, "sources.loki") || !strings.Contains(errOut, "TEST_LOKI_UNSET") {
				t.Errorf("exit %d after %d requests, stderr %q", code, f.requests, errOut)
			}
		})
	}
}

// TestProviderStatusFromLoki: a provider's outage just after a harmless deploy
// is not blamed on the deploy when the logs name the provider, or say "Service
// Unavailable", however little else they say (ADR-0024).
func TestProviderStatusFromLoki(t *testing.T) {
	from := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	changes := filepath.Join(t.TempDir(), "changes.yaml")
	write(t, changes, "- {time: \"2026-11-26T08:59:30Z\", kind: change, service: wallet-service, title: Deployed wallet-service v1.4.1}\n")
	const unclear = "150 of 150 errors could be a provider's"
	for _, tt := range []struct {
		name, line, peer string
		want, evidence   string
	}{
		{"a bare status and a URL", `Post "https://api.acme.com/v1/charges": HTTP 503`, "", "UNKNOWN low", unclear},
		{"a bare status and peer_field", "charge failed: HTTP 503", "api.acme.com", "UNKNOWN low", unclear},
		{"Go's status text and peer_field", "charge failed: 502 Bad Gateway", "api.acme.com", "UNKNOWN low", unclear},
		{"a gateway timeout and a URL", `Post "https://api.acme.com/v1/charges": 504 Gateway Timeout`, "", "UNKNOWN low", unclear},
		{"words, no host", "charge failed: HTTP 503 Service Unavailable", "", "UNKNOWN low", unclear},
		{"words and peer_field", "charge failed: HTTP 503 Service Unavailable", "api.acme.com", "UNKNOWN low", unclear},
		{"words and a URL", "503 Server Error: Service Unavailable for url: https://api.acme.com/v1/charges", "", "UNKNOWN low", unclear},
		{"Python's urllib and peer_field", "charge failed: HTTP Error 502: Bad Gateway", "api.acme.com", "UNKNOWN low", unclear},
		{"Java's URL connection", "Server returned HTTP response code: 503 for URL: https://api.acme.com/v1/charges", "", "UNKNOWN low", unclear},
		{"our 503 around a request the provider rejected", "HTTP 503 Service Unavailable: charge rejected: HTTP 400", "api.acme.com", "OUR_SIDE / change medium", "Deployed"},
		{"the provider rejected our request", "HTTP 502: charge rejected: HTTP 400", "api.acme.com", "OUR_SIDE / change medium", "Deployed"},
		// The known limit: nothing says that anyone else was involved.
		{"a bare status alone", "charge failed: HTTP 503", "", "OUR_SIDE / change medium", "Deployed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			labels := map[string]string{"service_name": "wallet-service", "detected_level": "error"}
			if tt.peer != "" {
				labels["peer_service"] = tt.peer
			}
			f := &fakeLoki{streams: []lokiStream{errorLogs(labels, tt.line, from.Add(3*time.Second), from.Add(15*time.Minute), 6*time.Second)}}
			cfg := lokiConfig(t, f, "    peer_field: peer_service\n") + "  changes_file: " + strconv.Quote(changes) + "\n"
			code, got, errOut := runPrometheusTimeline(t, cfg)
			if code != exitOK || got.Verdict == nil {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			evidence := strings.Join(got.Verdict.Evidence, "\n")
			if v := got.Verdict.Label + " " + got.Verdict.Confidence; v != tt.want || !strings.Contains(evidence, tt.evidence) {
				t.Errorf("got %s, want %s with %q in:\n%s", v, tt.want, tt.evidence, evidence)
			}
		})
	}
}
