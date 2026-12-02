package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector/prometheus"
	"github.com/alloteyphil/wasitus/internal/config"
)

const (
	mockpayProbe = "http://mockpay:8090/v1/ping"
	controlProbe = "http://prometheus:9090/-/healthy"
)

// fakeProbeProm serves an S2-like outage on Prometheus only: storefront's
// 5xx rise from the 09:10 bucket, mockpay's probe fails from 09:11 to 09:20,
// and lab-control's probe passes throughout. Probe queries must be exactly
// the ones the config asks for (label and range); any other is an error.
type fakeProbeProm struct {
	t          *testing.T
	label      string
	rng        time.Duration
	failProbes bool // answer probe queries with an error
}

// newFakeProbeProm expects the default probe label and range.
func newFakeProbeProm(t *testing.T) *fakeProbeProm {
	return &fakeProbeProm{t: t, label: config.DefaultProbeLabel, rng: config.DefaultProbeRange}
}

// probeTarget returns the target an exact probe query asks for.
func (f *fakeProbeProm) probeTarget(q string) (string, bool) {
	for _, target := range []string{mockpayProbe, controlProbe} {
		want, err := prometheus.ProbeQuery(f.label, target, f.rng)
		if err != nil {
			f.t.Fatal(err)
		}
		if q == want {
			return target, true
		}
	}
	return "", false
}

func (f *fakeProbeProm) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	q := r.PostForm.Get("query")
	target, isProbe := f.probeTarget(q)
	if !isProbe && strings.Contains(q, "probe_success") {
		f.t.Errorf("unexpected probe query %q (want label %s, range %s)", q, f.label, f.rng)
	}
	num := func(k string) float64 { v, _ := strconv.ParseFloat(r.PostForm.Get(k), 64); return v }
	start := time.Unix(int64(num("start")), 0).UTC()
	end := time.Unix(int64(num("end")), 0).UTC()
	step := time.Duration(num("step") * float64(time.Second))
	riseFrom := time.Date(2026, 11, 26, 9, 10, 0, 0, time.UTC)

	labels := map[string]string{"job": "storefront"}
	var values [][2]any
	for ts := start; !ts.After(end); ts = ts.Add(step) {
		var v int
		switch {
		case strings.HasPrefix(q, "ALERTS"):
			continue
		case strings.Contains(q, "probe_success"):
			if !isProbe {
				continue
			}
			if f.failProbes {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"status":"error","errorType":"internal","error":"boom"}`))
				return
			}
			v = 1
			labels = map[string]string{f.label: target}
			if target == mockpayProbe && !ts.Before(riseFrom.Add(time.Minute)) && !ts.After(riseFrom.Add(10*time.Minute)) {
				v = 0
			}
		case strings.Contains(q, `"5.."`):
			v = 3
			if ts.After(riseFrom) { // the point at t is the bucket before t
				v = 200
			}
		default:
			v = 600
		}
		values = append(values, [2]any{float64(ts.Unix()), strconv.Itoa(v)})
	}
	b, _ := json.Marshal(map[string]any{"status": "success", "data": map[string]any{
		"resultType": "matrix",
		"result":     []map[string]any{{"metric": labels, "values": values}},
	}})
	_, _ = w.Write(b)
}

const probesYAML = `probes:
  targets:
    - provider: mockpay
      target: ` + mockpayProbe + `
    - provider: lab-control
      target: ` + controlProbe + `
`

func TestProbesOnPrometheusOnly(t *testing.T) {
	tests := []struct {
		name, settings string
		label          string
		rng            time.Duration
		end            string // the run's end: the first passing step (09:21) less range-step
	}{
		{"defaults", "", "instance", 2 * time.Minute, "09:20"},
		{"configured label and range", "  probe_label: target\n  range: 3m\n", "target", 3 * time.Minute, "09:19"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(&fakeProbeProm{t: t, label: tt.label, rng: tt.rng})
			defer srv.Close()
			// A change log with nothing in it: "no change before the rise"
			// is read, not unknown.
			changes := filepath.Join(t.TempDir(), "changes.yaml")
			write(t, changes, "[]\n")
			cfg := promConfig(srv.URL) + "  changes_file: " + changes + "\n" +
				strings.Replace(probesYAML, "probes:\n", "probes:\n"+tt.settings, 1)

			code, got, errOut := runTimelineWindow(t, cfg, "2026-11-26T09:00:00Z", "2026-11-26T09:30:00Z")
			if code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			v := got.Verdict
			if v == nil || v.Label != "EXTERNAL / dependency" || v.Confidence != "medium" {
				t.Fatalf("verdict = %+v", v)
			}
			joined := strings.Join(v.Evidence, "\n")
			for _, w := range []string{
				"mockpay probe started failing at 09:11 UTC, as errors began to rise (from 2026-11-26 09:10 UTC)",
				"lab-control probe stayed healthy",
				"mockpay probe failed from 2026-11-26 09:11 to " + tt.end + " UTC",
			} {
				if !strings.Contains(joined, w) {
					t.Errorf("evidence missing %q:\n%s", w, joined)
				}
			}
			var probes []string
			for _, e := range got.Events {
				if e.Source == "probe" {
					probes = append(probes, e.Time.Format("15:04")+" "+e.Title)
				}
			}
			if want := "[09:11 mockpay probe failing (" + mockpayProbe + ")]"; fmt.Sprint(probes) != want {
				t.Errorf("probe events = %v, want %s", probes, want)
			}
		})
	}
}

// With no change source configured, "no change before the rise" is unknown,
// so the probe rule stays at low (review of ADR-0015).
func TestProbesNoChangeSource(t *testing.T) {
	srv := httptest.NewServer(newFakeProbeProm(t))
	defer srv.Close()

	code, got, errOut := runTimelineWindow(t, promConfig(srv.URL)+probesYAML, "2026-11-26T09:00:00Z", "2026-11-26T09:30:00Z")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	v := got.Verdict
	if v == nil || v.Label != "EXTERNAL / dependency" || v.Confidence != "low" ||
		!strings.Contains(strings.Join(v.Evidence, "\n"), "no change source is configured") {
		t.Fatalf("verdict = %+v", v)
	}
}

// A deploy before the rise lowers the verdict to low and is named, even
// though, ranked against the first symptom (the window start), it is not a
// candidate.
func TestProbesDeployBeforeRise(t *testing.T) {
	tests := []struct {
		at, service, conf string
		named             bool
	}{
		{"09:07", "storefront", "low", true},
		// Review regression (B1): the rise is known only to its bucket
		// (09:10 to 09:15), so a deploy inside it lowers the verdict too.
		{"09:11", "storefront", "low", true},
		{"09:16", "storefront", "medium", false}, // after the rise bucket: not a cause
		// Review regression (R4): a deploy of another service than the one
		// whose errors rose scores below MinChangeScore, but still counts.
		{"09:05", "orders-service", "low", true},
		// Any change in the hour before the rise bucket's end counts...
		{"08:16", "orders-service", "low", true},
		// ...but not one before that hour.
		{"08:14", "storefront", "medium", false},
	}
	for _, tt := range tests {
		t.Run(tt.at+" "+tt.service, func(t *testing.T) {
			srv := httptest.NewServer(newFakeProbeProm(t))
			defer srv.Close()
			dir := t.TempDir()
			write(t, filepath.Join(dir, "changes.yaml"),
				"- time: \"2026-11-26T"+tt.at+":00Z\"\n  change_type: deploy\n  service: "+tt.service+"\n  title: Deploy storefront v2.1.0\n")
			cfg := fmt.Sprintf("timezone: UTC\nlookback: 60m\nsources:\n  prometheus:\n    url: %s\n  changes_file: %s\n%s",
				srv.URL, filepath.Join(dir, "changes.yaml"), probesYAML)

			code, got, errOut := runTimelineWindow(t, cfg, "2026-11-26T09:00:00Z", "2026-11-26T09:30:00Z")
			if code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			v := got.Verdict
			named := v != nil && strings.Contains(strings.Join(v.Evidence, "\n"),
				"Deploy storefront v2.1.0 at "+tt.at+" UTC came before or during the rise")
			if v == nil || v.Label != "EXTERNAL / dependency" || v.Confidence != tt.conf || named != tt.named {
				t.Fatalf("verdict = %+v, want %s with the deploy named: %v", v, tt.conf, tt.named)
			}
		})
	}
}

// A failed probe query is a partial result and named in the evidence; the
// verdict does not decide on probes it could not read.
func TestProbesFailedQuery(t *testing.T) {
	fake := newFakeProbeProm(t)
	fake.failProbes = true
	srv := httptest.NewServer(fake)
	defer srv.Close()

	code, got, errOut := runTimelineWindow(t, promConfig(srv.URL)+probesYAML, "2026-11-26T09:00:00Z", "2026-11-26T09:30:00Z")
	if code != exitPartial || !strings.Contains(errOut, "probe: mockpay probe history") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	v := got.Verdict
	if v == nil || v.Label != "UNKNOWN" ||
		!strings.Contains(strings.Join(v.Evidence, "\n"), "probe history could not be read (mockpay, lab-control)") {
		t.Fatalf("verdict = %+v", v)
	}
}

// Without Prometheus only live probes run, and only for a window that
// reaches now; the result is a note, never an event.
func TestLiveProbeOnly(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	cfg := fmt.Sprintf("sources:\n  changes_file: changes.yaml\nprobes:\n  targets:\n    - {provider: mockpay, target: %q, live: true}\n", provider.URL)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "changes.yaml"), "[]\n")
	path := filepath.Join(dir, "wasitus.yaml")
	write(t, path, cfg)
	code, out, errOut := runCLI("timeline", "--config", path, "--from", "2026-11-26T09:30:00Z", "--to", "now", "--format", "json")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	var got timelineJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	warns := strings.Join(got.Warnings, "\n")
	for _, w := range []string{
		"probe: no sources.prometheus is configured, so probe history is not read",
		"probe: mockpay probe from this machine now: failed (503)",
	} {
		if !strings.Contains(warns, w) {
			t.Errorf("warnings missing %q:\n%s", w, warns)
		}
	}
	if len(got.Events) != 0 {
		t.Errorf("events = %+v, want none", got.Events)
	}
}
