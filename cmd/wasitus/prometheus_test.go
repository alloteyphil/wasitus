package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/render"
)

// fakePrometheus serves query_range like a Prometheus whose storefront gets
// base requests per 5-minute bucket, and window requests per bucket from
// winFrom on. ALERTS has one alert firing from alertFrom for alertFor.
type fakePrometheus struct {
	base, window       int
	errBase, errWindow int
	winFrom            time.Time
	alertFrom          time.Time
	alertFor           time.Duration
	status             int // non-zero: answer every request with it
	queries            []string
	requests           int
}

func (f *fakePrometheus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests++
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	_ = r.ParseForm()
	q := r.PostForm.Get("query")
	f.queries = append(f.queries, q)
	num := func(k string) float64 { v, _ := strconv.ParseFloat(r.PostForm.Get(k), 64); return v }
	start := time.UnixMilli(int64(num("start") * 1e3)).UTC()
	end := time.UnixMilli(int64(num("end") * 1e3)).UTC()
	step := time.Duration(num("step") * float64(time.Second))

	var values [][2]any
	labels := map[string]string{"job": "storefront"}
	for ts := start; !ts.After(end); ts = ts.Add(step) {
		var v int
		switch {
		case strings.HasPrefix(q, "ALERTS"):
			if ts.Before(f.alertFrom) || !ts.Before(f.alertFrom.Add(f.alertFor)) {
				continue
			}
			v = 1
			labels = map[string]string{"alertname": "StorefrontTrafficHigh", "job": "storefront", "severity": "warning"}
		case strings.Contains(q, `"5.."`):
			v = f.errBase
			if ts.After(f.winFrom) {
				v = f.errWindow
			}
		default:
			v = f.base
			if ts.After(f.winFrom) { // the point at t is the bucket before t
				v = f.window
			}
		}
		values = append(values, [2]any{float64(ts.Unix()), strconv.Itoa(v)})
	}
	b, _ := json.Marshal(map[string]any{"status": "success", "data": map[string]any{
		"resultType": "matrix",
		"result":     []map[string]any{{"metric": labels, "values": values}},
	}})
	_, _ = w.Write(b)
}

type timelineJSON struct {
	Events   []event.Event   `json:"events"`
	Verdict  *render.Verdict `json:"verdict"`
	Warnings []string        `json:"warnings"`
}

func runPrometheusTimeline(t *testing.T, cfgYAML string) (int, timelineJSON, string) {
	t.Helper()
	return runTimelineWindow(t, cfgYAML, "2026-11-26T09:00:00Z", "2026-11-26T09:15:00Z")
}

func runTimelineWindow(t *testing.T, cfgYAML, from, to string) (int, timelineJSON, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "wasitus.yaml")
	write(t, path, cfgYAML)
	code, out, errOut := runCLI("timeline", "--config", path, "--from", from, "--to", to, "--format", "json")
	var got timelineJSON
	if code != exitError {
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("decode output: %v\n%s", err, out)
		}
	}
	return code, got, errOut
}

func promConfig(url string) string {
	return fmt.Sprintf("timezone: UTC\nlookback: 60m\nsources:\n  prometheus:\n    url: %s\n", url)
}

func TestPrometheusOnlySurge(t *testing.T) {
	winFrom := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	fake := &fakePrometheus{base: 600, window: 6000, errBase: 2, errWindow: 20, winFrom: winFrom,
		alertFrom: winFrom.Add(4 * time.Minute), alertFor: 6 * time.Minute}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	code, got, errOut := runPrometheusTimeline(t, promConfig(srv.URL))
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	v := got.Verdict
	if v == nil || v.Label != "EXTERNAL / traffic" || v.Confidence != "medium" {
		t.Fatalf("verdict = %+v", v)
	}
	joined := strings.Join(v.Evidence, "\n")
	for _, w := range []string{"10x the 7-day median", "mix of errors could not be checked"} {
		if !strings.Contains(joined, w) {
			t.Errorf("evidence missing %q:\n%s", w, joined)
		}
	}
	var titles []string
	for _, e := range got.Events {
		if e.Source == "prometheus" {
			titles = append(titles, e.Time.Format("15:04")+" "+e.Title)
		}
	}
	if want := "[09:04 Alert FIRED: StorefrontTrafficHigh 09:10 Alert RESOLVED: StorefrontTrafficHigh]"; fmt.Sprint(titles) != want {
		t.Errorf("prometheus events = %v, want %s", titles, want)
	}
}

func TestPrometheusOnlyNoSurgeIsHonestUnknown(t *testing.T) {
	winFrom := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	fake := &fakePrometheus{base: 600, window: 600, errBase: 1, errWindow: 90, winFrom: winFrom}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	code, got, errOut := runPrometheusTimeline(t, promConfig(srv.URL))
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	v := got.Verdict
	if v == nil || v.Label != "UNKNOWN" {
		t.Fatalf("verdict = %+v", v)
	}
	joined := strings.Join(v.Evidence, "\n")
	if !strings.Contains(joined, "no error source is configured") || strings.Contains(joined, "could not be read completely") {
		t.Errorf("evidence should say no error source, not a failed one:\n%s", joined)
	}
}

// TestPrometheusAlertsReadUpToNow: with --to in the future, an alert that is
// firing now is not shown as resolved.
func TestPrometheusAlertsReadUpToNow(t *testing.T) {
	f := &fakePrometheus{base: 100, window: 100, winFrom: fixedNow, alertFrom: fixedNow.Add(-10 * time.Minute),
		alertFor: 10*time.Minute + time.Second} // the last point is now
	srv := httptest.NewServer(f)
	defer srv.Close()
	_, got, errOut := runTimelineWindow(t, promConfig(srv.URL),
		fixedNow.Add(-30*time.Minute).Format(time.RFC3339), fixedNow.Add(time.Hour).Format(time.RFC3339))
	var alerts []event.Event
	for _, e := range got.Events {
		if strings.HasPrefix(e.Title, "Alert ") {
			alerts = append(alerts, e)
		}
	}
	if len(alerts) != 1 || alerts[0].Title != "Alert FIRED: StorefrontTrafficHigh" || alerts[0].End != nil {
		t.Errorf("alerts = %+v, want one that is still firing; stderr %q", alerts, errOut)
	}
}

// TestTimeoutBeforeAnalysisIsPartial: a deadline that passes between
// collection and analysis must not look like a complete run. With alerts off
// the collector makes no request, so nothing else fails.
func TestTimeoutBeforeAnalysisIsPartial(t *testing.T) {
	dir := t.TempDir()
	path, bundled := filepath.Join(dir, "wasitus.yaml"), filepath.Join(dir, "bundle.json")
	write(t, path, "sources:\n  prometheus:\n    url: http://prometheus.test\n    alerts: false\n")
	const want = "analysis: no verdict: the run stopped before it could start"
	code, _, errOut := runCLI("timeline", "--config", path, "--from", "-1h", "--timeout", "0s", "--bundle", bundled)
	if code != exitPartial || !strings.Contains(errOut, want) {
		t.Errorf("exit %d, stderr %q; want exit %d and %q", code, errOut, exitPartial, want)
	}
	code, _, errOut = runCLI("replay", bundled)
	if code != exitPartial || !strings.Contains(errOut, want) {
		t.Errorf("replay: exit %d, stderr %q; want exit %d and %q", code, errOut, exitPartial, want)
	}
}

func TestPrometheusBadCredentials(t *testing.T) {
	fake := &fakePrometheus{status: http.StatusUnauthorized}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	t.Setenv("WASITUS_TEST_PROM_TOKEN", "wrong")

	code, got, errOut := runPrometheusTimeline(t, promConfig(srv.URL)+"    bearer_token_env: WASITUS_TEST_PROM_TOKEN\n")
	if code != exitPartial || !strings.Contains(errOut, "prometheus") || !strings.Contains(errOut, "unauthorized") {
		t.Fatalf("exit %d, stderr %q; want partial with the prometheus auth failure", code, errOut)
	}
	// The doomed traffic queries were not repeated after the alerts query
	// failed, and a backend failure is not reported as missing changes.
	if fake.requests != 1 {
		t.Errorf("Prometheus got %d requests, want 1 (traffic skipped after the auth failure)", fake.requests)
	}
	// Prometheus was the only source: the verdict says traffic was not read,
	// rather than giving no verdict (or reading it as "no surge").
	if got.Verdict == nil {
		t.Fatal("no verdict: the unread traffic is not reported")
	}
	evidence := strings.Join(got.Verdict.Evidence, "\n")
	// Without an error source, traffic also carries the error counts.
	const unread = "traffic could not be read, so neither a traffic surge nor a rise in errors was checked"
	if got.Verdict.Side != "UNKNOWN" || got.Verdict.Confidence != "low" || !strings.Contains(evidence, unread) {
		t.Errorf("verdict %s (%s), evidence:\n%s\nwant UNKNOWN (low) saying %q", got.Verdict.Side, got.Verdict.Confidence, evidence, unread)
	}
	if strings.Contains(evidence, "change source could not be read") {
		t.Errorf("evidence blames a change source: %v", got.Verdict.Evidence)
	}

	// A bundle records the failed source, and replay reads traffic as
	// missing too.
	dir := t.TempDir()
	cfg, path := filepath.Join(dir, "wasitus.yaml"), filepath.Join(dir, "b.json")
	write(t, cfg, promConfig(srv.URL)+"    bearer_token_env: WASITUS_TEST_PROM_TOKEN\n")
	if code, _, errOut := runCLI("timeline", "--config", cfg, "--from", "2026-11-26T09:00:00Z", "--to", "2026-11-26T09:15:00Z",
		"--bundle", path); code != exitPartial || strings.Contains(errOut, "replay_matches") {
		t.Fatalf("--bundle: exit %d, stderr %q", code, errOut)
	}
	b, err := readBundle(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	saveBundleFixture(t, "prometheus-unauthorized", data)
	if b.State.TrafficSource != bundle.SourceFailed || !b.State.AnalysisRan || b.ReplayMatches == nil || !*b.ReplayMatches {
		t.Errorf("bundle state %+v, replay_matches %v: want traffic failed, analysis ran, replay matching", b.State, b.ReplayMatches)
	}
	if _, out, _ := runCLI("replay", path); !strings.Contains(out, "traffic could not be read") {
		t.Errorf("replay does not report the unread traffic:\n%s", out)
	}
}

// With both backends, traffic comes from Prometheus and error samples from
// SigNoz (ADR-0012). SigNoz's own traffic shows no surge here, so a surge
// verdict proves Prometheus was used; the error-mix check ran because SigNoz
// supplied samples, so confidence may reach high.
func TestSigNozAndPrometheusTogether(t *testing.T) {
	winFrom := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	sc := scenarioFixture{
		ID: "both", WindowFrom: "2026-11-26T09:00:00Z", WindowTo: "2026-11-26T09:15:00Z",
		LookbackErrorSpans: []scenarioSpanBatch{{Count: 4, Start: "2026-11-26T08:15:00Z", StepSeconds: 300,
			Service: "storefront", Kind: "Server", HTTPStatus: "500", Message: "background validation error"}},
		ErrorSpans: []scenarioSpanBatch{{Count: 8, Start: "2026-11-26T09:01:00Z", StepSeconds: 60,
			Service: "storefront", Kind: "Server", HTTPStatus: "500", Message: "background validation error"}},
		Traffic: map[string]scenarioTraffic{"storefront": {BaselineReq: 600, BaselineErr: 3, WindowReq: 600, WindowErr: 3}},
	}
	sz := startScenarioSigNozServer(t, sc, winFrom, winFrom.Add(15*time.Minute))
	t.Setenv(testSigNozKeyEnv, "scenario-signoz-key")
	prom := &fakePrometheus{base: 600, window: 6000, errBase: 3, errWindow: 30, winFrom: winFrom}
	promSrv := httptest.NewServer(prom)
	defer promSrv.Close()

	cfg := fmt.Sprintf("timezone: UTC\nlookback: 60m\nsources:\n  signoz:\n    url: %s\n    api_key_env: %s\n  prometheus:\n    url: %s\n    alerts: false\n",
		sz.URL, testSigNozKeyEnv, promSrv.URL)
	code, got, errOut := runPrometheusTimeline(t, cfg)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if v := got.Verdict; v == nil || v.Label != "EXTERNAL / traffic" || v.Confidence != "high" {
		t.Fatalf("verdict = %+v, want EXTERNAL / traffic (high) from Prometheus traffic and SigNoz errors", got.Verdict)
	}
	for _, q := range prom.queries {
		if strings.HasPrefix(q, "ALERTS") {
			t.Errorf("alerts: false still queried ALERTS")
		}
	}
}

// Prometheus only, during a provider outage: errors jump, no surge, and the
// provider declares a major incident. The status page is the only thing that
// can decide, at low confidence (ADR-0013). A second, broken status page is
// named as unreadable without counting as a missing change source.
func TestPrometheusOnlyOutageWithStatusPage(t *testing.T) {
	winFrom := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	prom := httptest.NewServer(&fakePrometheus{base: 600, window: 600, errBase: 1, errWindow: 300, winFrom: winFrom})
	defer prom.Close()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(mockpayOutagePage))
	}))
	defer page.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer broken.Close()

	cfg := promConfig(prom.URL) + fmt.Sprintf("  status_pages:\n    - {provider: mockpay, url: %q}\n    - {provider: smsco, url: %q}\n", page.URL, broken.URL)
	code, got, errOut := runPrometheusTimeline(t, cfg)
	if code != exitPartial || !strings.Contains(errOut, "smsco") {
		t.Fatalf("exit %d, stderr %q; want partial naming the broken page", code, errOut)
	}
	v := got.Verdict
	if v == nil || v.Label != "EXTERNAL / dependency" || v.Confidence != "low" {
		t.Fatalf("verdict = %+v", v)
	}
	joined := strings.Join(v.Evidence, "\n")
	for _, w := range []string{"error rate 50.0% vs 0.2%", "mockpay declared a major incident while errors rose",
		`mockpay's status page reported "Payments API unavailable" (major) from 2026-11-26 09:01 UTC`,
		"a status page could not be read"} {
		if !strings.Contains(joined, w) {
			t.Errorf("evidence missing %q:\n%s", w, joined)
		}
	}
	if strings.Contains(joined, "change source could not be read") {
		t.Errorf("a status page is not a change source:\n%s", joined)
	}
	var external int
	for _, e := range got.Events {
		if e.Kind == event.KindExternal && e.Source == "statuspage" {
			external++
		}
	}
	if external != 1 {
		t.Errorf("status page events = %d, want 1", external)
	}
}

// The window ends 3 minutes into a bucket, and the errors start in that
// bucket. Rounding the window's end down used to drop it, so the traffic
// check saw only the calm before (found live with --to now).
func TestTrafficSeesTheRunningBucket(t *testing.T) {
	errorsFrom := time.Date(2026, 11, 26, 9, 10, 0, 0, time.UTC) // points after 09:10 = buckets from 09:10
	prom := httptest.NewServer(&fakePrometheus{base: 600, window: 600, errBase: 1, errWindow: 300, winFrom: errorsFrom})
	defer prom.Close()
	path := filepath.Join(t.TempDir(), "wasitus.yaml")
	write(t, path, promConfig(prom.URL))
	code, out, errOut := runCLI("timeline", "--config", path, "--from", "2026-11-26T09:00:00Z", "--to", "2026-11-26T09:13:00Z")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	// 09:00, 09:05 and the running 09:10 bucket: (1 + 1 + 300) / 1800.
	if !strings.Contains(out, "error rate 16.8%") {
		t.Errorf("the running bucket's errors are missing:\n%s", out)
	}
}

func TestPrometheusTokenEnvMissing(t *testing.T) {
	code, _, errOut := runPrometheusTimeline(t, promConfig("http://127.0.0.1:1")+"    bearer_token_env: WASITUS_TEST_UNSET_PROM_TOKEN\n")
	if code != exitError || !strings.Contains(errOut, "WASITUS_TEST_UNSET_PROM_TOKEN is not set") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestPrometheusBasicAuthPasswordMissing(t *testing.T) {
	cfg := promConfig("http://127.0.0.1:1") + "    basic_auth: {username: u, password_env: WASITUS_TEST_UNSET_PROM_PW}\n"
	code, _, errOut := runPrometheusTimeline(t, cfg)
	if code != exitError || !strings.Contains(errOut, "basic_auth") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}
