package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/bundle"
	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/config"
	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/traffic"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// truncatedErrors has 40 code errors from a window that held more.
type truncatedErrors struct{ err error }

func (truncatedErrors) Name() string { return "signoz" }

func (s truncatedErrors) ErrorSamples(_ context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	if w.From.Before(blameT0) {
		return nil, nil, nil // nothing before the window
	}
	out := make([]collector.ErrorSample, 40)
	for i := range out {
		out[i] = collector.ErrorSample{ID: fmt.Sprint(i), Service: "orders-service", Message: "boom", HTTPStatus: 500,
			Time: blameT0.Add(5*time.Minute + time.Duration(i)*time.Second)}
	}
	return out, nil, s.err
}

// TestTruncatedErrorsCapConfidence: part of the errors still gives a verdict,
// but never at high confidence, and a bundle replays to the same one.
func TestTruncatedErrorsCapConfidence(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	deploy := blameChange("deploy", "orders-service", "deploy", blameT0.Add(4*time.Minute))
	run := func(src collector.ErrorSource) *verdict.Result {
		t.Helper()
		res := analyzeIncident(context.Background(), analysisSources{Errors: src, Now: win.To}, runState{},
			analysisConfig{Lookback: time.Hour}, nil, win, []event.Event{deploy})
		if res.Decision == nil || len(res.Failures) != 0 {
			t.Fatalf("decision %v, failures %v", res.Decision, res.Failures)
		}
		return res.Decision
	}

	if got := run(truncatedErrors{}); got.Side != verdict.SideOurSide || got.Confidence != verdict.ConfidenceHigh {
		t.Fatalf("all errors read: %s %s, want our side at high", got.Label(), got.Confidence)
	}
	rec := &recorder{}
	live := run(rec.wrap(analysisSources{Errors: truncatedErrors{err: fmt.Errorf("logs: %w", collector.ErrTruncated)}}).Errors)
	if live.Side != verdict.SideOurSide || live.Confidence != verdict.ConfidenceMedium {
		t.Errorf("truncated: %s %s, want our side at medium", live.Label(), live.Confidence)
	}
	if ev := strings.Join(live.Evidence, "\n"); !strings.Contains(ev, "too many errors to read them all") {
		t.Errorf("evidence does not say the errors are partial:\n%s", ev)
	}
	b := bundle.Bundle{State: bundle.State{ErrorsSource: bundle.SourceOK, ErrorsSourceName: "signoz"}, ErrorQueries: rec.errors}
	if again := run(b.ErrorSource()); summarize(*again) != summarize(*live) {
		t.Errorf("replay gives %s %s, the run gave %s %s", again.Label(), again.Confidence, live.Label(), live.Confidence)
	}
}

// TestChangesThatNeverReachedProduction are not blamed, and the evidence
// says they were left out.
func TestChangesThatNeverReachedProduction(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	staging := blameChange("staging", "orders-service", "deploy", blameT0.Add(4*time.Minute))
	staging.Attrs[correlate.AttrNotLive] = "environment staging"
	branch := blameChange("branch", "orders-service", "merge", blameT0.Add(3*time.Minute))
	branch.Attrs[correlate.AttrNotLive] = "merged into feature/x, not main"
	for _, tt := range []struct {
		events []event.Event
		want   string
	}{
		{[]event.Event{staging}, "1 change that did not reach production is not considered"},
		{[]event.Event{staging, branch}, "2 changes that did not reach production are not considered"},
	} {
		res := analyzeIncident(context.Background(), analysisSources{Errors: truncatedErrors{}, Now: win.To}, runState{},
			analysisConfig{Lookback: time.Hour}, nil, win, tt.events)
		if got := res.Decision; got.Side != verdict.SideUnknown || !strings.Contains(strings.Join(got.Evidence, "\n"), tt.want) {
			t.Errorf("%s, want UNKNOWN with %q in:\n%s", got.Label(), tt.want, strings.Join(got.Evidence, "\n"))
		}
	}
}

// reviewErrors has n errors from 10 minutes into the window, and with noise
// also a background error every 30 seconds, the lookback included.
type reviewErrors struct {
	sample  collector.ErrorSample
	n       int
	noise   bool
	baseErr error // returned with the lookback's samples
}

func (reviewErrors) Name() string { return "signoz" }

func (s reviewErrors) ErrorSamples(_ context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	var out []collector.ErrorSample
	add := func(at time.Time, e collector.ErrorSample) {
		e.ID, e.Service, e.HTTPStatus, e.Time = fmt.Sprint(w.From.Unix(), len(out)), "orders-service", 500, at
		out = append(out, e)
	}
	if s.noise {
		for at := w.From; at.Before(w.To); at = at.Add(30 * time.Second) {
			add(at, collector.ErrorSample{Message: "background cache miss failure"})
		}
	}
	if w.From.Before(blameT0) {
		return out, nil, s.baseErr
	}
	for i := range s.n {
		add(blameT0.Add(10*time.Minute+time.Duration(i)*time.Second), s.sample)
	}
	return out, nil, nil
}

func reviewRun(t *testing.T, src collector.ErrorSource, events ...event.Event) analysisResult {
	t.Helper()
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	res := analyzeIncident(context.Background(), analysisSources{Errors: src, Now: win.To}, runState{},
		analysisConfig{Lookback: time.Hour, InternalHosts: []string{"wallet-service"}}, nil, win, events)
	if res.Decision == nil {
		t.Fatalf("no verdict; failures %v", res.Failures)
	}
	return res
}

// TestFailedProductionDeployIsNeverSilent: a failed deploy may have reached
// production, so it is named on every verdict and no weaker change is blamed
// in its place.
func TestFailedProductionDeployIsNeverSilent(t *testing.T) {
	const named = "failed deployment not blamed: failed-deploy"
	at := func(before int) time.Time { return blameT0.Add(time.Duration(10-before) * time.Minute) }
	failed := func(before int) event.Event {
		e := blameChange("failed-deploy", "orders-service", "deploy", at(before))
		e.Attrs[correlate.AttrFailedDeploy] = "failure"
		return e
	}
	other := func(before int) event.Event { return blameChange("other", "orders-service", "deploy", at(before)) }
	code := reviewErrors{sample: collector.ErrorSample{Message: "boom"}, n: 40}
	denied := reviewErrors{sample: collector.ErrorSample{Message: "AccessDenied: not authorized"}, n: 40}
	outage := reviewErrors{n: 40, sample: collector.ErrorSample{Message: "connection refused", Outbound: true, ServerAddress: "mockpay.example"}}

	tests := []struct {
		name   string
		src    reviewErrors
		events []event.Event
		label  string
		conf   verdict.Confidence
	}{
		{"alone", code, []event.Event{failed(2)}, "UNKNOWN", verdict.ConfidenceLow},
		{"an older change is not blamed for it", code, []event.Event{failed(2), other(15)}, "UNKNOWN", verdict.ConfidenceLow},
		{"an older, weak change", code, []event.Event{failed(2), other(40)}, "UNKNOWN", verdict.ConfidenceLow},
		{"a redeploy after it is blamed, not at high", code, []event.Event{failed(10), other(2)}, "OUR_SIDE / change", verdict.ConfidenceMedium},
		{"an old failure does not lower a new deploy", code, []event.Event{failed(55), other(2)}, "OUR_SIDE / change", verdict.ConfidenceHigh},
		{"access denied", denied, []event.Event{failed(2), other(15)}, "UNKNOWN", verdict.ConfidenceLow},
		{"a provider's outage", outage, []event.Event{failed(2)}, "EXTERNAL / dependency", verdict.ConfidenceHigh},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := reviewRun(t, tt.src, tt.events...).Decision
			if got.Label() != tt.label || got.Confidence != tt.conf {
				t.Errorf("%s %s, want %s %s", got.Label(), got.Confidence, tt.label, tt.conf)
			}
			if got.Change != nil && got.Change.Change.ID != "other" {
				t.Errorf("blamed %s", got.Change.Change.ID)
			}
			if ev := strings.Join(got.Evidence, "\n"); !strings.Contains(ev, named) {
				t.Errorf("evidence does not name the failed deploy:\n%s", ev)
			}
		})
	}
}

// TestOmittedChangeNamedBesideABlamedOne: a staging deploy left out is
// mentioned also when another change is blamed.
func TestOmittedChangeNamedBesideABlamedOne(t *testing.T) {
	staging := blameChange("staging", "orders-service", "deploy", blameT0.Add(9*time.Minute))
	staging.Attrs[correlate.AttrNotLive] = "environment staging"
	live := blameChange("live", "orders-service", "deploy", blameT0.Add(8*time.Minute))
	got := reviewRun(t, reviewErrors{sample: collector.ErrorSample{Message: "boom"}, n: 40}, staging, live).Decision
	if got.Change == nil || got.Change.Change.ID != "live" || got.Confidence != verdict.ConfidenceHigh {
		t.Errorf("%s %s, want the live deploy blamed at high", got.Label(), got.Confidence)
	}
	if ev := strings.Join(got.Evidence, "\n"); !strings.Contains(ev, "1 change that did not reach production is not considered") {
		t.Errorf("evidence does not mention the staging deploy:\n%s", ev)
	}
}

// TestServiceInANamespaceLikeADomain: our wallet-service in the namespace
// "app" failing after our deploy is our side.
func TestServiceInANamespaceLikeADomain(t *testing.T) {
	src := reviewErrors{n: 40, sample: collector.ErrorSample{Outbound: true, ServerAddress: "wallet-service.app:8080", Message: "connect: connection refused"}}
	wantBlamed(t, *reviewRun(t, src, blameChange("deploy", "orders-service", "deploy", blameT0.Add(8*time.Minute))).Decision, "deploy")
}

// TestTruncatedLookbackIsNotAFailure: part of the errors before the window
// still tells which were already happening.
func TestTruncatedLookbackIsNotAFailure(t *testing.T) {
	deploy := blameChange("deploy", "orders-service", "deploy", blameT0.Add(8*time.Minute))
	src := reviewErrors{sample: collector.ErrorSample{Message: "boom"}, n: 200, noise: true}
	full := reviewRun(t, src, deploy)
	wantBlamed(t, *full.Decision, "deploy")
	src.baseErr = fmt.Errorf("spans: %w", collector.ErrTruncated)
	part := reviewRun(t, src, deploy)
	if len(part.Failures) != 0 || strings.Contains(strings.Join(part.Warnings, "\n"), "could not be read") {
		t.Errorf("failures %v, warnings %v; want none", part.Failures, part.Warnings)
	}
	if summarize(*part.Decision) != summarize(*full.Decision) {
		t.Errorf("truncated lookback gives %s %s, want %s %s", part.Decision.Label(), part.Decision.Confidence,
			full.Decision.Label(), full.Decision.Confidence)
	}
}

// TestGitHubSettingsReachTheCollector runs the command: environments and
// branches from the config decide what counts, and a mapping for a repository
// that is not read is pointed out.
func TestGitHubSettingsReachTheCollector(t *testing.T) {
	t.Setenv(testTokenEnv, "fake-token-for-tests")
	fakeGitHubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			fmt.Fprint(w, `[{"number":7,"title":"hotfix","updated_at":"2026-11-26T09:31:00Z","merged_at":"2026-11-26T09:30:00Z",
				"base":{"ref":"release","repo":{"default_branch":"main"}}}]`)
		default:
			fmt.Fprint(w, `[]`)
		}
	})
	run := func(extra string) (out, errOut string) {
		path := filepath.Join(t.TempDir(), "wasitus.yaml")
		write(t, path, "sources:\n  github:\n    token_env: "+testTokenEnv+"\n    repos: [alloteyphil/wasitus]\n"+extra+
			"services: {alloteyphil/wasitus: orders-service, alloteyphil/wasitsu: wallet-service}\n")
		code, out, errOut := runCLI("timeline", "--config", path, "--from", "-1h")
		if code != exitOK {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		return out, errOut
	}
	out, errOut := run("")
	if !strings.Contains(out, "Merged PR #7 into release") {
		t.Errorf("without branches, want the merge marked:\n%s", out)
	}
	if !strings.Contains(errOut, "services lists alloteyphil/wasitsu") || !strings.Contains(errOut, "still counts as one of our hosts") {
		t.Errorf("stderr %q, want a warning about the unlisted repository", errOut)
	}
	if out, _ := run("    branches: [release]\n"); strings.Contains(out, "into release") {
		t.Errorf("with branches: [release], want the merge to count:\n%s", out)
	}
}

// TestFailedDeployNearTheRise: like any other change, a failed deploy just
// before errors rose keeps the probe rule from medium confidence.
func TestFailedDeployNearTheRise(t *testing.T) {
	failed := blameChange("failed-deploy", "orders-service", "deploy", blameT0.Add(8*time.Minute))
	failed.Attrs[correlate.AttrFailedDeploy] = "failure"
	staging := blameChange("staging", "orders-service", "deploy", blameT0.Add(8*time.Minute))
	staging.Attrs[correlate.AttrNotLive] = "environment staging"
	in := verdict.Input{NoErrorSource: true, ServiceTraffic: map[string]traffic.Result{"orders-service": {
		WindowErrorRate: 0.3, BaselineErrorRate: 0.01, WindowBuckets: 6, BaselineBuckets: 60, ExpectedRequests: 600,
		WindowRequests: 600, FirstRiseBucket: blameT0.Add(10 * time.Minute),
	}}}
	got := rankChangesAgainstRise([]event.Event{failed, staging}, in, time.Hour)
	if len(got) != 1 || got[0].Change.ID != "failed-deploy" {
		t.Errorf("changes near the rise = %+v, want only the failed deploy", got)
	}
}

// surgingTraffic is a steady 100 requests per bucket before the window and
// 1000 in it, with the same error rate.
type surgingTraffic struct{}

func (surgingTraffic) Name() string { return "signoz" }

func (surgingTraffic) TrafficBuckets(_ context.Context, w event.Window, step time.Duration) (map[string][]collector.TrafficBucket, []string, error) {
	var out []collector.TrafficBucket
	for at := w.From; at.Before(w.To); at = at.Add(step) {
		b := collector.TrafficBucket{Start: at, Requests: 100, Errors: 1}
		if !at.Before(blameT0) {
			b.Requests, b.Errors = 1000, 10
		}
		out = append(out, b)
	}
	return map[string][]collector.TrafficBucket{"orders-service": out}, nil, nil
}

// TestTruncatedLookbackCapsASurge: a surge confirmed against part of the
// earlier errors is at most medium, and the evidence says why.
func TestTruncatedLookbackCapsASurge(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	for _, tt := range []struct {
		name string
		err  error
		conf verdict.Confidence
	}{
		{"all read", nil, verdict.ConfidenceHigh},
		{"part read", collector.ErrTruncated, verdict.ConfidenceMedium},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := analysisSources{Errors: reviewErrors{noise: true, baseErr: tt.err}, Traffic: surgingTraffic{}, Now: win.To}
			got := analyzeIncident(context.Background(), src, runState{}, analysisConfig{Lookback: time.Hour}, nil, win, nil).Decision
			if got == nil || got.Label() != "EXTERNAL / traffic" || got.Confidence != tt.conf {
				t.Fatalf("verdict = %+v, want EXTERNAL / traffic at %s", got, tt.conf)
			}
			if named := strings.Contains(strings.Join(got.Evidence, "\n"), "too many errors before the window"); named != (tt.err != nil) {
				t.Errorf("partial mix named: %v, evidence %q", named, got.Evidence)
			}
		})
	}
}

// TestFailedLookbackReadBlamesNobody: without the error mix before the window,
// a surge that scaled up steady errors and a deploy that broke something look
// the same. The errors read before the failure must not settle it.
func TestFailedLookbackReadBlamesNobody(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	deploy := blameChange("deploy", "orders-service", "deploy", blameT0.Add(-2*time.Minute))
	for name, n := range map[string]int{"new errors after the deploy": 200, "only the steady errors": 0} {
		src := analysisSources{Traffic: surgingTraffic{}, Now: win.To, Errors: reviewErrors{
			sample: collector.ErrorSample{Message: "boom"}, n: n, noise: true, baseErr: errors.New("HTTP 500"),
		}}
		got := analyzeIncident(context.Background(), src, runState{}, analysisConfig{Lookback: time.Hour}, nil, win, []event.Event{deploy})
		if got.Decision == nil || len(got.Failures) == 0 {
			t.Fatalf("%s: verdict %+v, failures %v; want both", name, got.Decision, got.Failures)
		}
		if got.Decision.Side != verdict.SideUnknown || !strings.Contains(strings.Join(got.Decision.Evidence, "\n"), "cannot be told apart") {
			t.Errorf("%s: verdict %s, evidence %q; want UNKNOWN that says why", name, got.Decision.Label(), got.Decision.Evidence)
		}
	}
}

// TestGitHubEnvironmentsReachTheCollector: sources.github.environments
// decides which deployments count.
func TestGitHubEnvironmentsReachTheCollector(t *testing.T) {
	fakeGitHubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/statuses"):
			fmt.Fprint(w, `[{"state":"success"}]`)
		case strings.HasSuffix(r.URL.Path, "/deployments"):
			fmt.Fprint(w, `[{"id":1,"environment":"staging","created_at":"2026-11-26T09:10:00Z"}]`)
		default:
			fmt.Fprint(w, `[]`)
		}
	})
	lookup := func(string) (string, bool) { return "fake-token-for-tests", true }
	for _, tt := range []struct {
		environments []string
		notLive      string
	}{
		{nil, "environment staging"},
		{[]string{"staging"}, ""},
	} {
		c, err := newGitHubCollector(&config.GitHub{TokenEnv: "T", Repos: []string{"alloteyphil/wasitus"}, Environments: tt.environments}, nil, lookup)
		if err != nil {
			t.Fatal(err)
		}
		events, err := c.Collect(context.Background(), event.Window{From: blameT0, To: blameT0.Add(time.Hour)})
		if err != nil || len(events) != 1 {
			t.Fatalf("events %v, err %v", events, err)
		}
		if got := events[0].Attrs[correlate.AttrNotLive]; got != tt.notLive {
			t.Errorf("environments %v: not live %q, want %q", tt.environments, got, tt.notLive)
		}
	}
}

// TestErrorHistoryKeepsTheFirstTime: an error seen before and after a change is
// older than it, in whatever order the samples come.
func TestErrorHistoryKeepsTheFirstTime(t *testing.T) {
	early, late := blameT0.Add(-50*time.Minute), blameT0.Add(-time.Minute)
	for _, times := range [][]time.Time{{early, late}, {late, early}} {
		base := &baselineSamples{From: blameT0.Add(-time.Hour)}
		for _, at := range times {
			base.Samples = append(base.Samples, fingerprint.Sample{Time: at, Service: "orders-service", Message: "boom"})
		}
		h := errorHistory(true, base, event.Window{From: blameT0})
		if got := h.First[verdict.ErrorKind{Service: "orders-service", Signature: "boom"}]; len(h.First) != 1 || !got.Equal(early) {
			t.Errorf("samples at %v: first = %v, want only %v", times, h.First, early)
		}
	}
}

// halfReadTraffic is steady traffic whose baseline read fails after part of it.
type halfReadTraffic struct{ err error }

func (halfReadTraffic) Name() string { return "signoz" }

func (h halfReadTraffic) TrafficBuckets(_ context.Context, w event.Window, step time.Duration) (map[string][]collector.TrafficBucket, []string, error) {
	var out []collector.TrafficBucket
	for at := w.From; at.Before(w.To); at = at.Add(step) {
		out = append(out, collector.TrafficBucket{Start: at, Requests: 100, Errors: 1})
	}
	var err error
	if w.From.Before(blameT0.Add(-time.Hour)) {
		err = h.err
	}
	return map[string][]collector.TrafficBucket{"orders-service": out}, nil, err
}

// TestPartOfTheBaselineTrafficRulesOutNoSurge: traffic read before a failure
// does not count as compared, so errors older than the deploy do not blame it
// (ADR-0026).
func TestPartOfTheBaselineTrafficRulesOutNoSurge(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	deploy := blameChange("deploy", "orders-service", "deploy", blameT0.Add(-2*time.Minute))
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"all read", nil, "OUR_SIDE / change"},
		{"part read", errors.New("HTTP 500"), "UNKNOWN"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := analysisSources{Traffic: halfReadTraffic{tt.err}, Now: win.To, Errors: olderErrors{}}
			got := analyzeIncident(context.Background(), src, runState{}, analysisConfig{Lookback: time.Hour}, nil, win, []event.Event{deploy})
			if got.Decision == nil || got.Decision.Label() != tt.want {
				t.Fatalf("verdict %+v, want %s", got.Decision, tt.want)
			}
		})
	}
}

// olderErrors is one kind of error, every ten minutes before the deploy of the
// tests above and every ten seconds after it. baseErr is returned with the
// errors before the window.
type olderErrors struct{ baseErr error }

func (olderErrors) Name() string { return "signoz" }

func (o olderErrors) ErrorSamples(_ context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	step, err := 10*time.Second, error(nil)
	if w.From.Before(blameT0) {
		step, err = 10*time.Minute, o.baseErr
	}
	var out []collector.ErrorSample
	for at := w.From.Add(time.Second); at.Before(w.To); at = at.Add(step) {
		out = append(out, collector.ErrorSample{ID: at.String(), Time: at, Service: "orders-service", Message: "boom"})
	}
	return out, nil, err
}

// TestTruncatedLookbackIsNamedWithoutTraffic: without traffic, the errors
// before the window show which kinds are new, so the evidence says when only
// part of them was read, and confidence is at most medium (ADR-0026).
func TestTruncatedLookbackIsNamedWithoutTraffic(t *testing.T) {
	win := event.Window{From: blameT0, To: blameT0.Add(30 * time.Minute)}
	deploy := blameChange("deploy", "orders-service", "deploy", blameT0.Add(8*time.Minute))
	for _, tt := range []struct {
		name string
		err  error
		conf verdict.Confidence
	}{
		{"all read", nil, verdict.ConfidenceHigh},
		{"part read", collector.ErrTruncated, verdict.ConfidenceMedium},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := analysisSources{Now: win.To, Errors: reviewErrors{sample: collector.ErrorSample{Message: "boom"}, n: 200, baseErr: tt.err}}
			got := analyzeIncident(context.Background(), src, runState{}, analysisConfig{Lookback: time.Hour}, nil, win, []event.Event{deploy}).Decision
			if got == nil || got.Label() != "OUR_SIDE / change" || got.Confidence != tt.conf {
				t.Fatalf("verdict %+v, want OUR_SIDE / change at %s", got, tt.conf)
			}
			if named := strings.Contains(strings.Join(got.Evidence, "\n"), "too many errors before the window"); named != (tt.err != nil) {
				t.Errorf("partial read named: %v, evidence %q", named, got.Evidence)
			}
		})
	}
}

// mixedErrors is 60 samples of ours from 10 minutes into the window, and one
// timeout of a call to a provider.
type mixedErrors struct{ ours collector.ErrorSample }

func (mixedErrors) Name() string { return "signoz" }

func (m mixedErrors) ErrorSamples(_ context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	if w.From.Before(blameT0) {
		return nil, nil, nil
	}
	out := []collector.ErrorSample{{ID: "provider", Service: "orders-service", Time: blameT0.Add(11 * time.Minute), Outbound: true,
		ServerAddress: "api.acme.com", Message: "context deadline exceeded"}}
	for i := range 60 {
		s := m.ours
		s.ID, s.Service, s.Time = fmt.Sprint(i), "orders-service", blameT0.Add(10*time.Minute+time.Duration(i)*time.Second)
		out = append(out, s)
	}
	return out, nil, nil
}

// TestOwnServiceUnavailableIsNotAProviders: our own services say "Service
// Unavailable" too, so one provider error next to it does not make it theirs.
func TestOwnServiceUnavailableIsNotAProviders(t *testing.T) {
	deploy := blameChange("deploy", "orders-service", "deploy", blameT0.Add(8*time.Minute))
	for name, ours := range map[string]collector.ErrorSample{
		"our own answer":          {HTTPStatus: 503, Message: "503 Service Unavailable"},
		"a call to our own host":  {HTTPStatus: 503, Message: `Get "http://wallet-service:8080/pay": 503 Service Unavailable`},
		"around a provider's 400": {HTTPStatus: 503, Message: `503 Service Unavailable: Post "https://api.acme.com/v1/charges": 400 Bad Request`},
	} {
		t.Run(name, func(t *testing.T) {
			wantBlamed(t, *reviewRun(t, mixedErrors{ours}, deploy).Decision, "deploy")
		})
	}
}
