package prometheus

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestProbeQuery(t *testing.T) {
	tests := []struct {
		label, target string
		rng           time.Duration
		want          string
		err           string
	}{
		{"instance", "https://api.mockpay.example/v1/ping", 2 * time.Minute,
			`min by (instance) (min_over_time(probe_success{instance="https://api.mockpay.example/v1/ping"}[2m]))`, ""},
		// A quote or backslash in the target stays inside the string literal.
		{"target", `a"}) or vector(1) #\`, 5 * time.Minute,
			`min by (target) (min_over_time(probe_success{target="a\"}) or vector(1) #\\"}[5m]))`, ""},
		{"instance", "xé\x01", time.Minute, `probe_success{instance="xé\x01"}[1m]`, ""},
		{"probe.target", "x", time.Minute, "", "not a Prometheus label name"},
		{"instance", "x", 90 * time.Second, "", "whole number of minutes"},
		{"instance", "x", 0, "", "whole number of minutes"},
	}
	for _, tt := range tests {
		got, err := ProbeQuery(tt.label, tt.target, tt.rng)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("ProbeQuery(%q, %q) error = %v, want %q", tt.label, tt.target, err, tt.err)
			}
			continue
		}
		if err != nil || !strings.Contains(got, tt.want) {
			t.Errorf("ProbeQuery(%q, %q) = %q, %v; want %q", tt.label, tt.target, got, err, tt.want)
		}
	}
}

func TestProbeSuccess(t *testing.T) {
	f, srv := newFake(t)
	c, err := NewClient(Options{URL: srv.URL, BearerToken: "test-token"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	// Two series (two probers): the lower value wins at each time.
	f.results["min by (instance)"] = func(start, end time.Time, step time.Duration) string {
		var a, b []string
		for ts := start; !ts.After(end); ts = ts.Add(step) {
			va, vb := "1", "1"
			if ts.Minute()%3 == 0 {
				va = "0"
			}
			if ts.Minute()%3 == 1 {
				vb = "0"
			}
			a = append(a, fmt.Sprintf(`[%d,"%s"]`, ts.Unix(), va))
			if ts.Minute() != 5 { // prober b missed one step
				b = append(b, fmt.Sprintf(`[%d,"%s"]`, ts.Unix(), vb))
			}
		}
		return fmt.Sprintf(`{"status":"success","warnings":["w1"],"data":{"resultType":"matrix","result":[`+
			`{"metric":{"instance":"x","module":"a"},"values":[%s]},{"metric":{"instance":"x","module":"b"},"values":[%s]}]}}`,
			strings.Join(a, ","), strings.Join(b, ","))
	}
	got, warns, err := c.ProbeSuccess(context.Background(), "instance", "x", 2*time.Minute, t0.Add(30*time.Second), t0.Add(6*time.Minute+10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || warns[0] != "w1" {
		t.Errorf("warnings = %v", warns)
	}
	var vals []string
	for _, s := range got {
		vals = append(vals, fmt.Sprintf("%d=%g", s.Time.Minute(), s.Value))
	}
	if want := "0=0 1=0 2=1 3=0 4=0 5=1 6=0"; strings.Join(vals, " ") != want {
		t.Errorf("samples = %s, want %s", strings.Join(vals, " "), want)
	}
	form := f.forms[0]
	if form.Get("step") != "60" || form.Get("start") != fmt.Sprint(t0.Unix()) || form.Get("end") != fmt.Sprint(t0.Add(6*time.Minute).Unix()) {
		t.Errorf("range = %s..%s step %s, want whole minutes at a 60s step", form.Get("start"), form.Get("end"), form.Get("step"))
	}
	if h := f.reqs[0].Header.Get("Authorization"); h != "Bearer test-token" {
		t.Errorf("Authorization = %q, want the configured token", h)
	}

	if _, _, err := c.ProbeSuccess(context.Background(), "bad label", "x", 2*time.Minute, t0, t0); err == nil {
		t.Error("a bad label must be refused before any request")
	}
	f.status, f.body = 400, `{"status":"error","errorType":"bad_data","error":"parse error"}`
	if _, _, err := c.ProbeSuccess(context.Background(), "instance", "x", 2*time.Minute, t0, t0.Add(time.Hour)); err == nil ||
		!strings.Contains(err.Error(), "probe query") {
		t.Errorf("error = %v, want a probe query error", err)
	}
}
