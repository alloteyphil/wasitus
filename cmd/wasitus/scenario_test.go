package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/render"
)

var dominantShareRE = regexp.MustCompile(`(?m)^(\d+)% of errors \(`)

type scenarioFixture struct {
	ID                         string   `json:"id"`
	Name                       string   `json:"name"`
	WindowFrom                 string   `json:"window_from"`
	WindowTo                   string   `json:"window_to"`
	ExpectedSide               string   `json:"expected_side"`
	ExpectedCause              string   `json:"expected_cause"`
	ExpectedLabel              string   `json:"expected_label"`
	ExpectedEvidenceSubstrings []string `json:"expected_evidence_substrings"`
	// ExpectedMinDominantShare, when > 0, requires the "N% of errors" evidence
	// line to report a share of at least this fraction (guards cascade dilution).
	ExpectedMinDominantShare float64 `json:"expected_min_dominant_share"`
	ExpectedConfidence       string  `json:"expected_confidence"` // checked when set
	// StatusPage, when set, is mockpay's Statuspage incidents.json, served
	// and configured as sources.status_pages (ADR-0013).
	StatusPage         string                     `json:"status_page"`
	ChangesYAML        string                     `json:"changes_yaml"`
	GitHubDeployments  []json.RawMessage          `json:"github_deployments"`
	SigNozAlerts       []scenarioAlert            `json:"signoz_alerts"`
	ErrorSpans         []scenarioSpanBatch        `json:"error_spans"`
	ErrorLogs          []scenarioSpanBatch        `json:"error_logs"`
	LookbackErrorSpans []scenarioSpanBatch        `json:"lookback_error_spans"`
	Traffic            map[string]scenarioTraffic `json:"traffic"`
}

type scenarioAlert struct {
	RuleID   string  `json:"rule_id"`
	RuleName string  `json:"rule_name"`
	Severity string  `json:"severity"`
	Service  string  `json:"service"`
	FiredAt  string  `json:"fired_at"`
	Value    float64 `json:"value"`
}

type scenarioSpanBatch struct {
	Count         int    `json:"count"`
	Start         string `json:"start"`
	StepSeconds   int    `json:"step_seconds"`
	Service       string `json:"service"`
	Kind          string `json:"kind"`
	ServerAddress string `json:"server_address"`
	HTTPStatus    string `json:"http_status"`
	ExceptionType string `json:"exception_type"`
	Message       string `json:"message"`
}

type scenarioTraffic struct {
	BaselineReq int `json:"baseline_req"`
	BaselineErr int `json:"baseline_err"`
	WindowReq   int `json:"window_req"`
	WindowErr   int `json:"window_err"`
	// FreshMinutes, when > 0, plays a freshly started lab: history exists only
	// in the FreshMinutes before the window, with no earlier days.
	FreshMinutes int `json:"fresh_minutes"`
	// ZeroFilled, with FreshMinutes, answers like SigNoz with fillGaps: the
	// days before the lab started come back as 0-request buckets instead of
	// being left out (ADR-0019).
	ZeroFilled bool `json:"zero_filled"`
}

// TestScenario replays every staged incident scenario from docs/SCENARIOS.md
// (S1 through S8) end-to-end through the CLI against offline httptest servers.
// Run one scenario with: go test ./... -run Scenario/S3
func TestScenario(t *testing.T) {
	ids := []string{"S1", "S2", "S3", "S4", "S5", "S6", "S7", "S8"}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			path := filepath.Join("..", "..", "testdata", "scenarios", id, "scenario.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read fixture %s: %v", path, err)
			}
			var sc scenarioFixture
			if err := json.Unmarshal(data, &sc); err != nil {
				t.Fatalf("parse fixture %s: %v", path, err)
			}
			runScenarioCheck(t, sc)
		})
	}
}

// mockpayOutagePage is mockpay's status page during S2: a major incident from
// 09:01 UTC, still open.
const mockpayOutagePage = `{"incidents":[{"id":"inc-s2","name":"Payments API unavailable","status":"investigating",
 "impact":"major","created_at":"2026-11-26T09:03:00Z","started_at":"2026-11-26T09:01:00Z","resolved_at":null,
 "components":[{"name":"Payments API"}]}]}`

func loadScenario(t *testing.T, id string) scenarioFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "scenarios", id, "scenario.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sc scenarioFixture
	if err := json.Unmarshal(data, &sc); err != nil {
		t.Fatal(err)
	}
	return sc
}

// TestScenariosWithStatusPage replays scenarios with mockpay's status page
// configured (ADR-0013): it adds evidence, never changes a verdict.
func TestScenariosWithStatusPage(t *testing.T) {
	// S2: the declared outage matches the failing dependency.
	s2 := loadScenario(t, "S2")
	s2.ID, s2.StatusPage = "S2+status", mockpayOutagePage
	s2.ExpectedEvidenceSubstrings = append(s2.ExpectedEvidenceSubstrings,
		`mockpay's status page reported "Payments API unavailable" (major) from 2026-11-26 09:01 UTC, matching the failing dependency`)
	runScenarioCheck(t, s2)

	// S3: a suspended account never shows on a status page; an empty page
	// changes nothing.
	s3 := loadScenario(t, "S3")
	s3.ID, s3.StatusPage = "S3+status", `{"incidents":[]}`
	runScenarioCheck(t, s3)

	// S1: our own bad deploy stays blamed even if the provider has an
	// incident at the same time; the incident is shown for the responder.
	s1 := loadScenario(t, "S1")
	s1.ID, s1.StatusPage = "S1+status", mockpayOutagePage
	s1.ExpectedEvidenceSubstrings = append(s1.ExpectedEvidenceSubstrings, `mockpay's status page reported "Payments API unavailable"`)
	runScenarioCheck(t, s1)
}

// TestScenarioS6OnAFreshLab is S6 staged on a lab started 90 minutes earlier:
// no daily history, so the surge is judged against the hours just before it
// (ADR-0011), at medium confidence. It used to give UNKNOWN.
func TestScenarioS6OnAFreshLab(t *testing.T) {
	runScenarioCheck(t, scenarioFixture{
		ID:                 "S6-fresh",
		Name:               "Traffic surge on a freshly started lab",
		WindowFrom:         "2026-11-26T09:00:00Z",
		WindowTo:           "2026-11-26T09:15:00Z",
		ExpectedSide:       "EXTERNAL",
		ExpectedCause:      "traffic",
		ExpectedLabel:      "EXTERNAL / traffic",
		ExpectedConfidence: "medium",
		ExpectedEvidenceSubstrings: []string{
			"10x the median of the 2h before the window (not enough daily history)",
		},
		Traffic: map[string]scenarioTraffic{
			"storefront": {BaselineReq: 600, WindowReq: 6000, FreshMinutes: 90},
		},
	})
}

// TestScenarioS6OnAZeroFilledFreshLab is S6-fresh answered the way SigNoz
// answers with fillGaps: the 7 days before the lab started come back as
// zeros. Those buckets are no data (ADR-0019 decision 1), so the surge is
// judged against the 2 hours before the window, as on S6-fresh. Before
// ADR-0019 the zeros made a 7-day baseline of 0 and the near-idle guard
// cancelled the spike (bench pass 2, homepage-flood).
func TestScenarioS6OnAZeroFilledFreshLab(t *testing.T) {
	runScenarioCheck(t, scenarioFixture{
		ID:                 "S6-zero-filled",
		Name:               "Traffic surge on a fresh lab, gaps filled with zeros",
		WindowFrom:         "2026-11-26T09:00:00Z",
		WindowTo:           "2026-11-26T09:15:00Z",
		ExpectedSide:       "EXTERNAL",
		ExpectedCause:      "traffic",
		ExpectedLabel:      "EXTERNAL / traffic",
		ExpectedConfidence: "medium",
		ExpectedEvidenceSubstrings: []string{
			"10x the median of the 2h before the window (not enough daily history)",
		},
		Traffic: map[string]scenarioTraffic{
			"storefront": {BaselineReq: 600, WindowReq: 6000, FreshMinutes: 90, ZeroFilled: true},
		},
	})
}

// TestNoTrafficDataInWindowWarns: a SigNoz that has no span from any service
// in the window returns no traffic buckets (ADR-0019); the run says so
// instead of treating traffic as quiet.
func TestNoTrafficDataInWindowWarns(t *testing.T) {
	sc := scenarioFixture{
		ID:         "no-traffic",
		WindowFrom: "2026-11-26T09:00:00Z",
		WindowTo:   "2026-11-26T09:15:00Z",
		ErrorSpans: []scenarioSpanBatch{{
			Count:       5,
			Start:       "2026-11-26T09:01:00Z",
			StepSeconds: 30,
			Service:     "wallet-service",
			Kind:        "Server",
			HTTPStatus:  "500",
			Message:     "nil pointer dereference",
		}},
	}
	winFrom, _ := time.Parse(time.RFC3339, sc.WindowFrom)
	winTo, _ := time.Parse(time.RFC3339, sc.WindowTo)
	srv := startScenarioSigNozServer(t, sc, winFrom, winTo)
	cfgPath := filepath.Join(t.TempDir(), "wasitus.yaml")
	write(t, cfgPath, fmt.Sprintf("timezone: UTC\nsources:\n  signoz:\n    url: %s\n", srv.URL))
	code, _, errOut := runCLI("timeline", "--config", cfgPath, "--from", sc.WindowFrom, "--to", sc.WindowTo, "--format", "json")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(errOut, "signoz: no traffic data in the window, so a surge could not be checked") {
		t.Errorf("stderr %q does not say there was no traffic data", errOut)
	}
}

func TestScenarioS6WithSteadyBackgroundErrors(t *testing.T) {
	sc := scenarioFixture{
		ID:            "S6-bg",
		Name:          "Traffic surge with steady background errors",
		WindowFrom:    "2026-11-26T09:00:00Z",
		WindowTo:      "2026-11-26T09:15:00Z",
		ExpectedSide:  "EXTERNAL",
		ExpectedCause: "traffic",
		ExpectedLabel: "EXTERNAL / traffic",
		ExpectedEvidenceSubstrings: []string{
			"10x",
			"no error class rose above its baseline rate",
			"storefront carried 100.0% of the added requests",
		},
		LookbackErrorSpans: []scenarioSpanBatch{{
			Count:         4,
			Start:         "2026-11-26T08:15:00Z",
			StepSeconds:   300,
			Service:       "orders-service",
			Kind:          "Server",
			HTTPStatus:    "500",
			ExceptionType: "*errors.errorString",
			Message:       "background validation error",
		}},
		ErrorSpans: []scenarioSpanBatch{{
			Count:         8,
			Start:         "2026-11-26T09:01:00Z",
			StepSeconds:   60,
			Service:       "orders-service",
			Kind:          "Server",
			HTTPStatus:    "500",
			ExceptionType: "*errors.errorString",
			Message:       "background validation error",
		}},
		Traffic: map[string]scenarioTraffic{
			"storefront": {BaselineReq: 600, BaselineErr: 3, WindowReq: 6000, WindowErr: 30},
		},
	}
	runScenarioCheck(t, sc)
}

func runScenarioCheck(t *testing.T, sc scenarioFixture) {
	t.Helper()

	winFrom, err := time.Parse(time.RFC3339, sc.WindowFrom)
	if err != nil {
		t.Fatalf("parse window_from: %v", err)
	}
	winTo, err := time.Parse(time.RFC3339, sc.WindowTo)
	if err != nil {
		t.Fatalf("parse window_to: %v", err)
	}

	szSrv := startScenarioSigNozServer(t, sc, winFrom, winTo)
	t.Setenv(testSigNozKeyEnv, "scenario-signoz-key")

	dir := t.TempDir()
	var cfgBuf strings.Builder
	fmt.Fprintf(&cfgBuf, "timezone: UTC\nlookback: 60m\nsources:\n  signoz:\n    url: %s\n    api_key_env: %s\n", szSrv.URL, testSigNozKeyEnv)

	if sc.StatusPage != "" {
		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(sc.StatusPage))
		}))
		t.Cleanup(page.Close)
		fmt.Fprintf(&cfgBuf, "  status_pages:\n    - {provider: mockpay, url: %q, hosts: [mockpay]}\n", page.URL)
	}

	if sc.ChangesYAML != "" {
		changesPath := filepath.Join(dir, "changes.yaml")
		write(t, changesPath, sc.ChangesYAML)
		fmt.Fprintf(&cfgBuf, "  changes_file: changes.yaml\n")
	}

	if len(sc.GitHubDeployments) > 0 {
		t.Setenv(testTokenEnv, "scenario-github-token")
		deploysJSON, err := json.Marshal(sc.GitHubDeployments)
		if err != nil {
			t.Fatal(err)
		}
		fakeGitHubAPI(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/repos/alloteyphil/wasitus/deployments" {
				_, _ = w.Write(deploysJSON)
				return
			}
			_, _ = w.Write([]byte("[]"))
		})
		fmt.Fprintf(&cfgBuf, "  github:\n    token_env: %s\n    repos: [alloteyphil/wasitus]\nservices:\n  alloteyphil/wasitus: orders-service\n", testTokenEnv)
	}

	cfgPath := filepath.Join(dir, "wasitus.yaml")
	write(t, cfgPath, cfgBuf.String())

	// 1. Run with JSON output and verify the structured verdict contract.
	code, out, errOut := runCLI("timeline",
		"--config", cfgPath,
		"--from", sc.WindowFrom,
		"--to", sc.WindowTo,
		"--format", "json",
	)
	if code != exitOK {
		t.Fatalf("%s (%s): exit = %d, stderr = %q", sc.ID, sc.Name, code, errOut)
	}

	var report struct {
		Verdict *render.Verdict `json:"verdict"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%s: decode JSON output: %v\n%s", sc.ID, err, out)
	}
	if report.Verdict == nil {
		t.Fatalf("%s: missing verdict in JSON output:\n%s", sc.ID, out)
	}
	if report.Verdict.Side != sc.ExpectedSide {
		t.Errorf("%s (%s): Side = %q, want %q (evidence: %v)", sc.ID, sc.Name, report.Verdict.Side, sc.ExpectedSide, report.Verdict.Evidence)
	}
	if report.Verdict.Cause != sc.ExpectedCause {
		t.Errorf("%s (%s): Cause = %q, want %q (evidence: %v)", sc.ID, sc.Name, report.Verdict.Cause, sc.ExpectedCause, report.Verdict.Evidence)
	}
	if report.Verdict.Label != sc.ExpectedLabel {
		t.Errorf("%s (%s): Label = %q, want %q", sc.ID, sc.Name, report.Verdict.Label, sc.ExpectedLabel)
	}
	if sc.ExpectedConfidence != "" && report.Verdict.Confidence != sc.ExpectedConfidence {
		t.Errorf("%s (%s): Confidence = %q, want %q", sc.ID, sc.Name, report.Verdict.Confidence, sc.ExpectedConfidence)
	}
	evidenceJoined := strings.Join(report.Verdict.Evidence, "\n")
	for _, want := range sc.ExpectedEvidenceSubstrings {
		if !strings.Contains(evidenceJoined, want) {
			t.Errorf("%s (%s): evidence missing %q\ngot:\n%s", sc.ID, sc.Name, want, evidenceJoined)
		}
	}
	if sc.ExpectedMinDominantShare > 0 {
		m := dominantShareRE.FindStringSubmatch(evidenceJoined)
		if m == nil {
			t.Errorf("%s (%s): missing \"N%% of errors\" evidence line:\n%s", sc.ID, sc.Name, evidenceJoined)
		} else {
			pct, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatalf("%s: parse dominant share: %v", sc.ID, err)
			}
			got := float64(pct) / 100
			if got+1e-9 < sc.ExpectedMinDominantShare {
				t.Errorf("%s (%s): dominant share %.0f%% < required %.0f%% (cascade dilution too high):\n%s",
					sc.ID, sc.Name, got*100, sc.ExpectedMinDominantShare*100, evidenceJoined)
			}
		}
	}

	// 2. Verify the table, markdown and slack formats also render cleanly and carry the verdict label.
	for _, format := range []string{"table", "markdown", "slack"} {
		c2, o2, e2 := runCLI("timeline",
			"--config", cfgPath,
			"--from", sc.WindowFrom,
			"--to", sc.WindowTo,
			"--format", format,
		)
		if c2 != exitOK {
			t.Errorf("%s (%s) format=%s: exit = %d, stderr = %q", sc.ID, sc.Name, format, c2, e2)
		}
		if !strings.Contains(o2, sc.ExpectedLabel) {
			t.Errorf("%s (%s) format=%s: output missing verdict label %q:\n%s", sc.ID, sc.Name, format, sc.ExpectedLabel, o2)
		}
	}

	// 3. With --bundle: the same output, and a bundle that replays to the
	// same verdict (ADR-0017).
	checkScenarioBundle(t, sc, cfgPath, out, report.Verdict)
}

func checkScenarioBundle(t *testing.T, sc scenarioFixture, cfgPath, wantOut string, want *render.Verdict) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bundle.json")
	code, out, errOut := runCLI("timeline", "--config", cfgPath, "--from", sc.WindowFrom, "--to", sc.WindowTo,
		"--format", "json", "--bundle", path)
	if code != exitOK {
		t.Fatalf("%s --bundle: exit = %d, stderr = %q", sc.ID, code, errOut)
	}
	if out != wantOut {
		t.Errorf("%s: --bundle changed the output", sc.ID)
	}
	if strings.Contains(errOut, "bundle:") {
		t.Errorf("%s: bundle warning: %s", sc.ID, errOut)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("%s: bundle mode %v, want 0600", sc.ID, info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bundle.Decode(data)
	if err != nil {
		t.Fatalf("%s: %v", sc.ID, err)
	}
	if b.ReplayMatches == nil || !*b.ReplayMatches {
		t.Errorf("%s: replay_matches = %v, replayed %+v, want true", sc.ID, b.ReplayMatches, b.Replayed)
	}
	if b.Verdict == nil || b.Verdict.Side != want.Side || b.Verdict.Cause != want.Cause || b.Verdict.Confidence != want.Confidence {
		t.Errorf("%s: bundle verdict %+v, run printed %s/%s (%s)", sc.ID, b.Verdict, want.Side, want.Cause, want.Confidence)
	}
	res, err := replayBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	if res.Decision == nil || summarize(*res.Decision) != *b.Verdict {
		t.Errorf("%s: replay gives %+v, bundle says %+v", sc.ID, res.Decision, b.Verdict)
	}
	for _, e := range b.Events {
		if e.Link != "" {
			t.Errorf("%s: event %s keeps its link", sc.ID, e.ID)
		}
	}
	checkScenarioReplay(t, sc.ID, path, wantOut)
	saveBundleFixture(t, "synthetic-"+sc.ID, data)
}

// checkScenarioReplay runs `wasitus replay` on a scenario's bundle: it must
// print the live run's verdict and error groups (ADR-0017: the verdict is
// what must match; events lose links and attributes).
func checkScenarioReplay(t *testing.T, id, path, liveOut string) {
	t.Helper()
	code, out, errOut := runCLI("replay", "--format", "json", path)
	if code != exitOK {
		t.Fatalf("%s replay: exit %d, stderr %q", id, code, errOut)
	}
	if errOut != "" {
		t.Errorf("%s replay: stderr %q, want none", id, errOut)
	}
	type report struct {
		Window      map[string]any    `json:"window"`
		ErrorGroups []json.RawMessage `json:"error_groups"`
		Verdict     json.RawMessage   `json:"verdict"`
		Events      []json.RawMessage `json:"events"`
	}
	var live, replayed report
	if err := json.Unmarshal([]byte(liveOut), &live); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &replayed); err != nil {
		t.Fatalf("%s replay output: %v", id, err)
	}
	for _, k := range []string{"from", "to", "lookback"} {
		if live.Window[k] != replayed.Window[k] {
			t.Errorf("%s replay: window %s %v, live %v", id, k, replayed.Window[k], live.Window[k])
		}
	}
	if !reflect.DeepEqual(live.Verdict, replayed.Verdict) {
		t.Errorf("%s replay verdict:\n%s\nlive:\n%s", id, replayed.Verdict, live.Verdict)
	}
	if !reflect.DeepEqual(live.ErrorGroups, replayed.ErrorGroups) {
		t.Errorf("%s replay error groups differ:\n%s\nlive:\n%s", id, replayed.ErrorGroups, live.ErrorGroups)
	}
	if len(live.Events) != len(replayed.Events) {
		t.Errorf("%s replay: %d events, live %d", id, len(replayed.Events), len(live.Events))
	}
}

func startScenarioSigNozServer(t *testing.T, sc scenarioFixture, winFrom, winTo time.Time) *httptest.Server {
	t.Helper()

	allSpans := expandSpanBatches(sc.ID+"-win", sc.ErrorSpans)
	allSpans = append(allSpans, expandSpanBatches(sc.ID+"-lb", sc.LookbackErrorSpans)...)
	allLogs := expandSpanBatches(sc.ID+"-log", sc.ErrorLogs)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/version":
			fmt.Fprint(w, `{"version":"v0.149.0","setupCompleted":true}`)
		case r.URL.Path == "/api/v3/rules":
			writeRulesResponse(w, sc.SigNozAlerts)
		case strings.HasPrefix(r.URL.Path, "/api/v2/rules/") && strings.HasSuffix(r.URL.Path, "/history/timeline"):
			ruleID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v2/rules/"), "/history/timeline")
			writeRuleHistoryResponse(w, ruleID, sc.SigNozAlerts)
		case r.URL.Path == "/api/v5/query_range":
			var req struct {
				Start          int64  `json:"start"`
				End            int64  `json:"end"`
				RequestType    string `json:"requestType"`
				CompositeQuery struct {
					Queries []struct {
						Spec struct {
							Signal       string `json:"signal"`
							StepInterval int64  `json:"stepInterval"`
						} `json:"spec"`
					} `json:"queries"`
				} `json:"compositeQuery"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.RequestType == "time_series" {
				var stepSec int64
				if len(req.CompositeQuery.Queries) > 0 {
					stepSec = req.CompositeQuery.Queries[0].Spec.StepInterval
				}
				writeTrafficResponse(w, req.Start, req.End, stepSec, sc.Traffic, winFrom, winTo)
				return
			}
			signal := ""
			if len(req.CompositeQuery.Queries) > 0 {
				signal = req.CompositeQuery.Queries[0].Spec.Signal
			}
			if signal == "logs" {
				writeErrorLogsResponse(w, req.Start, req.End, allLogs)
				return
			}
			writeErrorSpansResponse(w, req.Start, req.End, allSpans)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type syntheticSpan struct {
	ID            string
	Time          time.Time
	Service       string
	Kind          string
	ServerAddress string
	HTTPStatus    string
	ExceptionType string
	Message       string
}

func expandSpanBatches(prefix string, batches []scenarioSpanBatch) []syntheticSpan {
	var out []syntheticSpan
	seq := 0
	for _, b := range batches {
		start, err := time.Parse(time.RFC3339, b.Start)
		if err != nil {
			panic(err)
		}
		step := time.Duration(b.StepSeconds) * time.Second
		if step <= 0 {
			step = 10 * time.Second
		}
		for i := range b.Count {
			seq++
			out = append(out, syntheticSpan{
				ID:            fmt.Sprintf("%s-%04d", prefix, seq),
				Time:          start.Add(time.Duration(i) * step),
				Service:       b.Service,
				Kind:          b.Kind,
				ServerAddress: b.ServerAddress,
				HTTPStatus:    b.HTTPStatus,
				ExceptionType: b.ExceptionType,
				Message:       b.Message,
			})
		}
	}
	return out
}

func writeRulesResponse(w http.ResponseWriter, alerts []scenarioAlert) {
	seen := make(map[string]bool)
	var rules []map[string]any
	for _, a := range alerts {
		if seen[a.RuleID] {
			continue
		}
		seen[a.RuleID] = true
		rules = append(rules, map[string]any{
			"id":     a.RuleID,
			"alert":  a.RuleName,
			"labels": map[string]string{"severity": a.Severity},
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success",
		"data": map[string]any{
			"rules": rules,
			"total": len(rules),
		},
	})
}

func writeRuleHistoryResponse(w http.ResponseWriter, ruleID string, alerts []scenarioAlert) {
	var items []map[string]any
	for i, a := range alerts {
		if a.RuleID != ruleID {
			continue
		}
		ts, err := time.Parse(time.RFC3339, a.FiredAt)
		if err != nil {
			panic(err)
		}
		items = append(items, map[string]any{
			"ruleId":       a.RuleID,
			"ruleName":     a.RuleName,
			"state":        "firing",
			"stateChanged": true,
			"unixMilli":    ts.UnixMilli(),
			"fingerprint":  i + 1,
			"value":        a.Value,
			"labels": []map[string]any{
				{"key": map[string]string{"name": "service.name"}, "value": a.Service},
			},
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success",
		"data": map[string]any{
			"items": items,
			"total": len(items),
		},
	})
}

func writeErrorSpansResponse(w http.ResponseWriter, startMs, endMs int64, spans []syntheticSpan) {
	var rows []map[string]any
	for _, s := range spans {
		ms := s.Time.UnixMilli()
		if ms < startMs || ms > endMs {
			continue
		}
		attrs := map[string]any{}
		if s.ServerAddress != "" {
			attrs["server.address"] = s.ServerAddress
		}
		events := []map[string]any{}
		if s.ExceptionType != "" || s.Message != "" {
			events = append(events, map[string]any{
				"name": "exception",
				"attributes": map[string]any{
					"exception.type":    s.ExceptionType,
					"exception.message": s.Message,
				},
			})
		}
		rowData := map[string]any{
			"span_id":              s.ID,
			"trace_id":             "tr-" + s.ID,
			"kind_string":          s.Kind,
			"response_status_code": s.HTTPStatus,
			"resource":             map[string]any{"service.name": s.Service},
			"attributes":           attrs,
			"events":               events,
		}
		rows = append(rows, map[string]any{
			"timestamp": s.Time.UTC().Format(time.RFC3339Nano),
			"data":      rowData,
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success",
		"data": map[string]any{
			"type": "raw",
			"data": map[string]any{
				"results": []map[string]any{{
					"queryName": "A",
					"rows":      rows,
				}},
			},
		},
	})
}

func writeErrorLogsResponse(w http.ResponseWriter, startMs, endMs int64, logs []syntheticSpan) {
	var rows []map[string]any
	for _, s := range logs {
		ms := s.Time.UnixMilli()
		if ms < startMs || ms > endMs {
			continue
		}
		attrsNum := map[string]any{}
		if s.HTTPStatus != "" {
			if n, err := strconv.Atoi(s.HTTPStatus); err == nil {
				attrsNum["http.response.status_code"] = n
			}
		}
		attrsStr := map[string]any{}
		if s.ServerAddress != "" {
			attrsStr["server.address"] = s.ServerAddress
		}
		rows = append(rows, map[string]any{
			"data": map[string]any{
				"id":                "log-" + s.ID,
				"timestamp":         s.Time.UnixNano(),
				"trace_id":          "tr-" + s.ID,
				"span_id":           s.ID,
				"severity_text":     "ERROR",
				"severity_number":   17,
				"body":              s.Message,
				"resources_string":  map[string]any{"service.name": s.Service},
				"attributes_string": attrsStr,
				"attributes_number": attrsNum,
			},
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success",
		"data": map[string]any{
			"type": "raw",
			"data": map[string]any{
				"results": []map[string]any{{
					"queryName": "A",
					"rows":      rows,
				}},
			},
		},
	})
}

func writeTrafficResponse(
	w http.ResponseWriter,
	startMs, endMs, stepSec int64,
	spec map[string]scenarioTraffic,
	winFrom, winTo time.Time,
) {
	if stepSec <= 0 {
		stepSec = 300
	}
	step := time.Duration(stepSec) * time.Second
	start := time.UnixMilli(startMs).UTC().Truncate(step)
	end := time.UnixMilli(endMs).UTC()

	var svcs []string
	for svc := range spec {
		svcs = append(svcs, svc)
	}
	slices.Sort(svcs)

	var reqSeries, errSeries []map[string]any
	for _, svc := range svcs {
		st := spec[svc]
		var reqVals, errVals []map[string]any
		for cur := start; cur.Before(end); cur = cur.Add(step) {
			inWindow := !cur.Before(winFrom) && cur.Before(winTo)
			reqs, errs := st.BaselineReq, st.BaselineErr
			if inWindow {
				reqs, errs = st.WindowReq, st.WindowErr
			}
			// Only emit baseline buckets around the incident time-of-day (plus/minus
			// 15 minutes) to keep test payloads compact while covering every day's
			// same-time-of-day slot required by traffic.Analyze.
			if !inWindow && st.FreshMinutes > 0 {
				if cur.Before(winFrom.Add(-time.Duration(st.FreshMinutes) * time.Minute)) {
					if !st.ZeroFilled {
						continue
					}
					reqs, errs = 0, 0
				}
			} else if !inWindow {
				tod := cur.Hour()*60 + cur.Minute()
				fromTod := winFrom.Hour()*60 + winFrom.Minute()
				toTod := winTo.Hour()*60 + winTo.Minute()
				if tod < fromTod-15 || tod > toTod+15 {
					continue
				}
			}
			reqVals = append(reqVals, map[string]any{"timestamp": cur.UnixMilli(), "value": float64(reqs)})
			errVals = append(errVals, map[string]any{"timestamp": cur.UnixMilli(), "value": float64(errs)})
		}
		labels := []map[string]any{{"key": map[string]string{"name": "service.name"}, "value": svc}}
		reqSeries = append(reqSeries, map[string]any{"labels": labels, "values": reqVals})
		errSeries = append(errSeries, map[string]any{"labels": labels, "values": errVals})
	}

	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success",
		"data": map[string]any{
			"type": "time_series",
			"data": map[string]any{
				"results": []map[string]any{
					{"queryName": "A", "aggregations": []map[string]any{{"index": 0, "series": reqSeries}}},
					{"queryName": "B", "aggregations": []map[string]any{{"index": 0, "series": errSeries}}},
				},
			},
		},
	})
}

func TestTimelineFormatsRedactionAndUserRules(t *testing.T) {
	dir := t.TempDir()
	changesPath := filepath.Join(dir, "changes.yaml")
	write(t, changesPath, "- time: \"2026-11-26 09:30\"\n  service: orders-service\n  title: \"Notified alice@example.com about deploy\"\n")

	cfgPath := filepath.Join(dir, "wasitus.yaml")
	write(t, cfgPath, "timezone: UTC\nsources:\n  changes_file: changes.yaml\n")

	// Default redaction strips email across formats.
	for _, format := range []string{"table", "markdown", "json"} {
		code, out, errOut := runCLI("timeline", "--config", cfgPath, "--from", "-1h", "--format", format)
		if code != exitOK || errOut != "" {
			t.Fatalf("format=%s: exit %d, stderr %q", format, code, errOut)
		}
		if strings.Contains(out, "alice@example.com") {
			t.Errorf("format=%s: leaked email with default redaction:\n%s", format, out)
		}
		if !strings.Contains(out, "[email]") {
			t.Errorf("format=%s: missing [email] placeholder:\n%s", format, out)
		}
	}

	// --no-redact disables redaction locally.
	code, out, errOut := runCLI("timeline", "--config", cfgPath, "--from", "-1h", "--no-redact")
	if code != exitOK || errOut != "" {
		t.Fatalf("--no-redact: exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, "alice@example.com") {
		t.Errorf("--no-redact: expected raw email in output:\n%s", out)
	}

	// Invalid --format returns exitUsage.
	code, _, errOut = runCLI("timeline", "--config", cfgPath, "--from", "-1h", "--format", "xml")
	if code != exitUsage || !strings.Contains(errOut, "unknown format") {
		t.Errorf("invalid format: exit %d, stderr %q; want exit %d", code, errOut, exitUsage)
	}

	// Invalid rules_file fails fast with exitError.
	badRules := filepath.Join(dir, "bad-rules.yaml")
	write(t, badRules, "- id: bad\n  class: nonsense\n  match:\n    any:\n      - http_status: 500\n")
	badCfg := filepath.Join(dir, "bad-rules-wasitus.yaml")
	write(t, badCfg, "timezone: UTC\nsources:\n  changes_file: changes.yaml\nrules_file: bad-rules.yaml\n")
	code, _, errOut = runCLI("timeline", "--config", badCfg, "--from", "-1h")
	if code != exitError || !strings.Contains(errOut, "load rules_file") {
		t.Errorf("bad rules_file: exit %d, stderr %q; want exit %d", code, errOut, exitError)
	}

	// Missing rules_file fails fast with exitError.
	missingCfg := filepath.Join(dir, "missing-rules-wasitus.yaml")
	write(t, missingCfg, "timezone: UTC\nsources:\n  changes_file: changes.yaml\nrules_file: does-not-exist.yaml\n")
	code, _, errOut = runCLI("timeline", "--config", missingCfg, "--from", "-1h")
	if code != exitError || !strings.Contains(errOut, "read rules_file") {
		t.Errorf("missing rules_file: exit %d, stderr %q; want exit %d", code, errOut, exitError)
	}

	// Custom rules_file overrides classification end-to-end.
	customRules := filepath.Join(dir, "custom-rules.yaml")
	write(t, customRules, "- id: custom-billing-code\n  class: account\n  match:\n    any:\n      - message_contains: \"CUSTOM_BILLING_HOLD\"\n")
	sc := scenarioFixture{
		ID:         "custom",
		WindowFrom: "2026-11-26T09:00:00Z",
		WindowTo:   "2026-11-26T09:15:00Z",
		ErrorSpans: []scenarioSpanBatch{{
			Count:       5,
			Start:       "2026-11-26T09:01:00Z",
			StepSeconds: 30,
			Service:     "wallet-service",
			Kind:        "Server",
			HTTPStatus:  "500",
			Message:     "payment rejected: CUSTOM_BILLING_HOLD",
		}},
		// Steady traffic: a window with no traffic data at all now warns
		// (ADR-0019), and this test wants no stderr.
		Traffic: map[string]scenarioTraffic{"wallet-service": {BaselineReq: 600, WindowReq: 600}},
	}
	winFrom, _ := time.Parse(time.RFC3339, sc.WindowFrom)
	winTo, _ := time.Parse(time.RFC3339, sc.WindowTo)
	szSrv := startScenarioSigNozServer(t, sc, winFrom, winTo)
	customCfg := filepath.Join(dir, "custom-wasitus.yaml")
	write(t, customCfg, fmt.Sprintf("timezone: UTC\nsources:\n  signoz:\n    url: %s\nrules_file: custom-rules.yaml\n", szSrv.URL))
	code, out, errOut = runCLI("timeline", "--config", customCfg, "--from", sc.WindowFrom, "--to", sc.WindowTo, "--format", "json")
	if code != exitOK || errOut != "" {
		t.Fatalf("custom rules: exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, `"EXTERNAL / account"`) || !strings.Contains(out, `"custom-billing-code"`) {
		t.Errorf("custom rules output did not apply custom rule:\n%s", out)
	}
}

func TestExternalEventDoesNotPoisonInternalHosts(t *testing.T) {
	sc := scenarioFixture{
		ID:            "ext-host",
		Name:          "External event naming mockpay",
		WindowFrom:    "2026-11-26T09:00:00Z",
		WindowTo:      "2026-11-26T09:15:00Z",
		ExpectedSide:  "EXTERNAL",
		ExpectedCause: "dependency",
		ExpectedLabel: "EXTERNAL / dependency",
		ChangesYAML:   "- time: \"2026-11-26T09:01:00Z\"\n  kind: external\n  service: mockpay\n  title: \"mockpay status page: degraded\"\n",
		ErrorSpans: []scenarioSpanBatch{{
			Count:         8,
			Start:         "2026-11-26T09:01:00Z",
			StepSeconds:   30,
			Service:       "wallet-service",
			Kind:          "Client",
			ServerAddress: "mockpay",
			HTTPStatus:    "503",
			Message:       "mockpay rejected the charge: HTTP 503 ServiceUnavailable",
		}},
		// Steady traffic: a window with no traffic data at all now warns
		// (ADR-0019), and this test wants no stderr.
		Traffic: map[string]scenarioTraffic{"wallet-service": {BaselineReq: 600, WindowReq: 600}},
	}
	runScenarioCheck(t, sc)
}

func TestUnalignedTrafficWindowDetectsSpike(t *testing.T) {
	winFrom := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	winTo := time.Date(2026, 11, 26, 9, 15, 0, 0, time.UTC)
	sc := scenarioFixture{
		ID:         "S6-unaligned",
		WindowFrom: "2026-11-26T09:02:13Z",
		WindowTo:   "2026-11-26T09:17:42Z",
		Traffic: map[string]scenarioTraffic{
			"storefront": {BaselineReq: 600, BaselineErr: 0, WindowReq: 6000, WindowErr: 0},
		},
	}
	szSrv := startScenarioSigNozServer(t, sc, winFrom, winTo)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "wasitus.yaml")
	write(t, cfgPath, fmt.Sprintf("timezone: UTC\nsources:\n  signoz:\n    url: %s\n", szSrv.URL))

	code, out, errOut := runCLI("timeline",
		"--config", cfgPath,
		"--from", sc.WindowFrom,
		"--to", sc.WindowTo,
		"--format", "json",
	)
	if code != exitOK || errOut != "" {
		t.Fatalf("unaligned traffic: exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, `"EXTERNAL / traffic"`) {
		t.Errorf("unaligned window missed traffic spike:\n%s", out)
	}
}

func TestAnalyzeIncidentPartialFailureAndStderrRedaction(t *testing.T) {
	const rawEmail = "bob@example.com"
	spans := expandSpanBatches("p", []scenarioSpanBatch{{
		Count:         5,
		Start:         "2026-11-26T09:01:00Z",
		StepSeconds:   30,
		Service:       "wallet-service",
		Kind:          "Client",
		ServerAddress: "mockpay",
		HTTPStatus:    "402",
		Message:       "mockpay rejected the charge: HTTP 402 AccountSuspended",
	}})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			fmt.Fprint(w, `{"version":"v0.149.0","setupCompleted":true}`)
		case "/api/v3/rules":
			fmt.Fprint(w, `{"status":"success","data":{"rules":[],"total":0}}`)
		case "/api/v5/query_range":
			var req struct {
				Start          int64  `json:"start"`
				End            int64  `json:"end"`
				RequestType    string `json:"requestType"`
				CompositeQuery struct {
					Queries []struct {
						Spec struct {
							Signal string `json:"signal"`
						} `json:"spec"`
					} `json:"queries"`
				} `json:"compositeQuery"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.RequestType == "time_series" {
				http.Error(w, `{"error":{"message":"query failed for `+rawEmail+`"}}`, http.StatusInternalServerError)
				return
			}
			if len(req.CompositeQuery.Queries) > 0 && req.CompositeQuery.Queries[0].Spec.Signal == "logs" {
				fmt.Fprint(w, `{"status":"success","data":{"type":"raw","data":{"results":[{"queryName":"A","rows":[]}]}}}`)
				return
			}
			writeErrorSpansResponse(w, req.Start, req.End, spans)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "wasitus.yaml")
	write(t, cfgPath, fmt.Sprintf("timezone: UTC\nsources:\n  signoz:\n    url: %s\n", srv.URL))

	// Default: traffic fails -> exitPartial, verdict still rendered, stderr redacted.
	code, out, errOut := runCLI("timeline",
		"--config", cfgPath,
		"--from", "2026-11-26T09:00:00Z",
		"--to", "2026-11-26T09:15:00Z",
		"--format", "json",
	)
	if code != exitPartial {
		t.Fatalf("partial analysis exit = %d, want %d (stderr: %q)", code, exitPartial, errOut)
	}
	if !strings.Contains(out, `"EXTERNAL / account"`) {
		t.Errorf("partial analysis should still render verdict:\n%s", out)
	}
	if strings.Contains(errOut, rawEmail) || !strings.Contains(errOut, "[email]") {
		t.Errorf("stderr should redact email by default, got: %q", errOut)
	}

	// --no-redact: raw email preserved on stderr.
	code, _, errOut = runCLI("timeline",
		"--config", cfgPath,
		"--from", "2026-11-26T09:00:00Z",
		"--to", "2026-11-26T09:15:00Z",
		"--no-redact",
	)
	if code != exitPartial || !strings.Contains(errOut, rawEmail) {
		t.Errorf("--no-redact stderr = %q (exit %d), want raw email", errOut, code)
	}
}
