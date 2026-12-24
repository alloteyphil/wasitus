package bundle

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/collector/expiry"
	"github.com/alloteyphil/wasitus/internal/collector/probe"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/redact"
)

var t0 = time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)

// sample is a small valid bundle.
func sample() *Bundle {
	end := t0.Add(5 * time.Minute)
	return &Bundle{
		Version: Version, Wasitus: Tool{Version: "0.3.0-dev"},
		From: t0, To: t0.Add(30 * time.Minute), Lookback: "1h0m0s", Now: t0.Add(40 * time.Minute),
		State: State{AnalysisRan: true, ErrorsSource: SourceOK, ErrorsSourceName: "signoz",
			TrafficSource: SourceOK, TrafficSourceName: "signoz", ExpiryConfigured: true, ProbesConfigured: true},
		InternalHosts: []string{"localhost", "orders-service"},
		Events: []event.Event{
			{ID: "github:acme/shop:pr:7", Time: t0, Kind: event.KindChange, Source: "github", Service: "orders-service", Severity: event.SeverityInfo,
				Title: "Fix checkout for jane@example.com, see https://wiki.acme.test/runbook", Link: "https://github.com/acme/shop/pull/7",
				Attrs: map[string]string{"change_type": "deploy", "author": "jane", "sha": "abc123"}},
			{ID: "a1", Time: t0.Add(2 * time.Minute), Kind: event.KindSymptom, Source: "signoz", Service: "orders-service", Severity: event.SeverityCritical,
				Title: "High error rate", Link: "http://signoz/alerts/1",
				Attrs: map[string]string{"state": "firing", "fingerprint": "4146700350817127748", "rule_name": "Errors for jane@example.com", "rule_id": "1"}},
			{ID: "sp1", Time: t0, Kind: event.KindExternal, Source: "statuspage", Title: "Payments down", Severity: event.SeverityWarning,
				Attrs: map[string]string{"provider": "mockpay", "provider_hosts": "mockpay,api.mockpay.test", "relevant": "true", "impact": "major", "incident": "Payments down", "components": "API"}},
		},
		ErrorQueries: []ErrorQuery{{From: t0, To: t0.Add(30 * time.Minute), Samples: []collector.ErrorSample{
			{Time: t0.Add(3 * time.Minute), Service: "orders-service", ServerAddress: "10.0.0.7", Peer: "https://acme:s3cretpw@ledger.test/v1?api_key=abcdef123456", Message: "card 4111 1111 1111 1111 declined from 10.1.2.3 via [2001:db8::1]",
				ExceptionType: "PaymentError", Attrs: map[string]string{"code": "x", "user.email": "jane@example.com"}},
		}, Warnings: []string{"note for jane@example.com"}}},
		TrafficQueries: []TrafficQuery{{From: t0, To: t0.Add(30 * time.Minute), Step: "5m0s",
			Buckets: map[string][]collector.TrafficBucket{"storefront": {{Start: t0, Requests: 100, Errors: 3}}}}},
		Probes:   []ProbeHistory{{Provider: "mockpay", Target: "https://probe:s3cretpw@api.mockpay.test/ping?api_key=abcdef123456", Hosts: []string{"api.mockpay.test"}, First: t0, Steps: []int8{1, 2}, Runs: []ProbeRun{{Start: t0, End: &end}}}},
		Expiries: []Expiry{{Kind: "certificate", Subject: "shop.test:443", Expires: t0, CheckedAt: t0.Add(40 * time.Minute)}},
		Failures: []string{"github: token for jane@example.com rejected"},
		Verdict:  &Verdict{Side: "OUR_SIDE", Cause: "change", Confidence: "high", ChangeID: "github:acme/shop:pr:7"},
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	b := sample()
	data, err := Encode(b)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, b) {
		t.Errorf("round trip changed the bundle:\n got %+v\nwant %+v", got, b)
	}
}

func TestDecodeRefuses(t *testing.T) {
	valid, err := Encode(sample())
	if err != nil {
		t.Fatal(err)
	}
	// edit changes the encoded sample; a pattern it does not find fails the
	// test, so a case can never test the valid bundle by mistake.
	edit := func(old, new string) string {
		if !strings.Contains(string(valid), old) {
			t.Fatalf("encoded sample has no %s", old)
		}
		return strings.Replace(string(valid), old, new, 1)
	}
	tests := []struct {
		name, data, want string
	}{
		{"not JSON", "{", "decode bundle"},
		{"no version", `{"from": "2026-11-26T09:00:00Z"}`, "not an evidence bundle"},
		{"newer version", edit(`"bundle_version":1`, `"bundle_version":2`), "unsupported bundle version 2"},
		{"unknown field", edit(`"bundle_version":1,`, `"bundle_version":1,"extra":true,`), "unknown field"},
		{"window backwards", edit(`"to":"2026-11-26T09:30:00Z"`, `"to":"2026-11-26T08:00:00Z"`), "to is not after from"},
		{"no now", edit(`"now":"2026-11-26T09:40:00Z"`, `"now":"0001-01-01T00:00:00Z"`), "must be set"},
		{"bad lookback", edit(`"lookback":"1h0m0s"`, `"lookback":"soon"`), "lookback"},
		{"negative lookback", edit(`"lookback":"1h0m0s"`, `"lookback":"-1h0m0s"`), "want 0 to 24h0m0s"},
		{"huge lookback", edit(`"lookback":"1h0m0s"`, `"lookback":"2562047h"`), "want 0 to 24h0m0s"},
		{"invalid event", edit(`"kind":"change"`, `"kind":"rumour"`), "invalid kind"},
		{"bad source state", edit(`"errors_source":"ok"`, `"errors_source":"maybe"`), "source state"},
		{"logs only without an error source", edit(`"errors_source":"ok"`, `"errors_source":"failed","no_client_spans":true`), "no_client_spans"},
		{"bad step", edit(`"step":"5m0s"`, `"step":"0s"`), "not a positive duration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Decode([]byte(tt.data))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Decode error %v, want one containing %q", err, tt.want)
			}
		})
	}
	if _, err := Decode([]byte(edit(`"bundle_version":1`, `"bundle_version":2`))); !errors.Is(err, ErrVersion) {
		t.Errorf("newer version: %v, want ErrVersion", err)
	}
}

func FuzzDecode(f *testing.F) {
	valid, err := Encode(sample())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid)
	f.Add([]byte(`{"bundle_version": 1}`))
	f.Add([]byte(`{"bundle_version": 1, "from": "2026-11-26T09:00:00Z", "to": "2026-11-26T09:30:00Z", "lookback": "0s", "state": {"errors_source": "none", "traffic_source": "none"}}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		b, err := Decode(data)
		if err != nil {
			return
		}
		// Whatever decodes must encode again and replay without panicking.
		if _, err := Encode(b); err != nil {
			t.Fatalf("decoded bundle does not encode: %v", err)
		}
		win := event.Window{From: b.From, To: b.To}
		if s := b.ErrorSource(); s != nil {
			_, _, _ = s.ErrorSamples(context.Background(), win)
		}
		if s := b.TrafficSource(); s != nil {
			_, _, _ = s.TrafficBuckets(context.Background(), win, 5*time.Minute)
		}
		if p := b.ProbeSource(); p != nil {
			_ = p.Histories()
		}
		if e := b.ExpirySource(); e != nil {
			_ = e.Findings()
		}
		b.Redact(redact.New(), []string{"code"})
	})
}

func TestRedact(t *testing.T) {
	b := sample()
	b.Redact(redact.New(), []string{"code", "user.email"})

	change, alert, page := b.Events[0], b.Events[1], b.Events[2]
	if change.Link != "" || alert.Link != "" {
		t.Errorf("links kept: %q, %q", change.Link, alert.Link)
	}
	if strings.Contains(change.Title, "jane@") {
		t.Errorf("change title not redacted: %q", change.Title)
	}
	if want := map[string]string{"change_type": "deploy"}; !reflect.DeepEqual(change.Attrs, want) {
		t.Errorf("change attrs %v, want %v (author and sha dropped)", change.Attrs, want)
	}
	// A fingerprint that passes the Luhn check must survive: it is a key.
	if alert.Attrs["fingerprint"] != "4146700350817127748" || alert.Attrs["state"] != "firing" || alert.Attrs["rule_id"] != "1" {
		t.Errorf("structural alert attrs changed: %v", alert.Attrs)
	}
	if strings.Contains(alert.Attrs["rule_name"], "jane@") {
		t.Errorf("rule_name not redacted: %q", alert.Attrs["rule_name"])
	}
	if _, ok := page.Attrs["components"]; ok {
		t.Errorf("unread attribute components kept: %v", page.Attrs)
	}
	if page.Attrs["provider_hosts"] != "mockpay,api.mockpay.test" {
		t.Errorf("status-page hosts changed: %q", page.Attrs["provider_hosts"])
	}

	s := b.ErrorQueries[0].Samples[0]
	if strings.Contains(s.Message, "4111") || !strings.Contains(s.Message, "10.1.2.3") {
		t.Errorf("message %q: want the card redacted and the IP kept", s.Message)
	}
	if s.ServerAddress != "10.0.0.7" || s.Service != "orders-service" || s.Peer != "ledger.test" {
		t.Errorf("structural sample fields changed: %+v", s)
	}
	if strings.Contains(s.Attrs["user.email"], "jane@") || s.Attrs["code"] != "x" {
		t.Errorf("sample attrs %v: want values redacted, keys kept", s.Attrs)
	}
	if strings.Contains(b.ErrorQueries[0].Warnings[0], "jane@") || strings.Contains(b.Failures[0], "jane@") {
		t.Errorf("warning or failure not redacted: %q, %q", b.ErrorQueries[0].Warnings, b.Failures)
	}

	h := b.Header
	checks := map[string]struct{ got, want []string }{
		"services":     {h.Services, []string{"orders-service", "storefront"}},
		"hosts":        {h.Hosts, []string{"10.0.0.7", "api.mockpay.test", "ledger.test", "localhost", "mockpay", "orders-service", "wiki.acme.test"}},
		"ips":          {h.IPAddresses, []string{"10.0.0.7", "10.1.2.3", "2001:db8::1"}},
		"repositories": {h.Repositories, []string{"acme/shop"}},
		"providers":    {h.Providers, []string{"mockpay"}},
		"probes":       {h.ProbeTargets, []string{b.Probes[0].Target}},
		"expiry":       {h.ExpirySubjects, []string{"shop.test:443"}},
	}
	for name, c := range checks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("header %s = %q, want %q", name, c.got, c.want)
		}
	}
	// The probe target is redacted, in the probes and in the header.
	for _, s := range []string{b.Probes[0].Target, strings.Join(h.ProbeTargets, " ")} {
		if strings.Contains(s, "s3cretpw") || strings.Contains(s, "abcdef123456") {
			t.Errorf("probe target keeps a secret: %q", s)
		}
	}
	if h.RulesFile {
		t.Error("rules_file set with no rules")
	}
	if !h.TrafficVolumes || h.Note == "" {
		t.Errorf("header traffic volumes %v, note %q", h.TrafficVolumes, h.Note)
	}
}

func TestIPAddresses(t *testing.T) {
	for _, tt := range []struct {
		text string
		want []string
	}{
		{"via [2001:db8::1]:443", []string{"2001:db8::1"}},
		{"peer fe80::1:2:3.", []string{"fe80::1:2:3"}},
		{"peer ::ffff:10.0.0.5", []string{"10.0.0.5"}},                               // listed by its IPv4 part
		{"64:ff9b::192.0.2.33 refused", []string{"192.0.2.33", "64:ff9b::c000:221"}}, // both are in the text
		{"tokio::runtime::task panicked at Option::unwrap()", nil},
		{"Cache::Get; std::vector", nil},
		{"loopback ::1 and bare ::", nil},
		{"at 12:30:45, mac aa:bb:cc:dd:ee:ff", nil},
		{"x2001:db8::1 is glued on", []string{"db8::1"}}, // read as key "x2001": over-listing is the safe side
		{"client ip:2001:db8::1 refused", []string{"2001:db8::1"}},
		{"peer:fe80::1%eth0 timeout", []string{"fe80::1"}},
		{"node:2001:db8::1", []string{"2001:db8::1"}}, // key ends in hex letters
		{"Foo::dead::beef and std::vector", nil},
	} {
		if got := ipAddresses(tt.text); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ipAddresses(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}

func TestRedactDropsSampleAttrsNoRuleReads(t *testing.T) {
	b := sample()
	b.Redact(redact.New(), nil)
	if a := b.ErrorQueries[0].Samples[0].Attrs; a != nil {
		t.Errorf("sample attrs %v kept with no rule reading them", a)
	}
}

func TestReplaySources(t *testing.T) {
	b := sample()
	b.ErrorQueries = append(b.ErrorQueries, ErrorQuery{From: t0.Add(-time.Hour), To: t0, Error: "query timed out", Warnings: []string{"partial"}})
	win := event.Window{From: t0, To: t0.Add(30 * time.Minute)}
	ctx := context.Background()

	es := b.ErrorSource()
	if es.Name() != "signoz" {
		t.Errorf("error source name %q", es.Name())
	}
	if s, _, err := es.ErrorSamples(ctx, win); err != nil || len(s) != 1 {
		t.Errorf("window samples %d, err %v; want 1, nil", len(s), err)
	}
	if _, w, err := es.ErrorSamples(ctx, event.Window{From: t0.Add(-time.Hour), To: t0}); err == nil || err.Error() != "query timed out" || len(w) != 1 {
		t.Errorf("recorded failure: warnings %v, err %v", w, err)
	}
	if _, _, err := es.ErrorSamples(ctx, event.Window{From: t0, To: t0.Add(time.Hour)}); !errors.Is(err, ErrNotRecorded) {
		t.Errorf("unrecorded window: %v, want ErrNotRecorded", err)
	}

	ts := b.TrafficSource()
	if ts.Name() != "signoz" {
		t.Errorf("traffic source name %q", ts.Name())
	}
	if m, _, err := ts.TrafficBuckets(ctx, win, 5*time.Minute); err != nil || len(m["storefront"]) != 1 {
		t.Errorf("traffic %v, err %v", m, err)
	}
	if _, _, err := ts.TrafficBuckets(ctx, win, time.Minute); !errors.Is(err, ErrNotRecorded) {
		t.Errorf("other step: %v, want ErrNotRecorded", err)
	}

	b.State.ErrorsSource, b.State.TrafficSource = SourceFailed, SourceNone
	b.State.ProbesConfigured, b.State.ExpiryConfigured = false, false
	if b.ErrorSource() != nil || b.TrafficSource() != nil || b.ProbeSource() != nil || b.ExpirySource() != nil {
		t.Error("sources returned for a run that had none usable")
	}
}

func TestProbeAndExpiryRoundTrip(t *testing.T) {
	end := t0.Add(5 * time.Minute)
	hist := []probe.History{{
		Target: probe.Target{Provider: "mockpay", Target: "https://api.mockpay.test/ping", Hosts: []string{"api.mockpay.test"}, LiveURL: "https://secret.test"},
		First:  t0, Steps: []probe.StepValue{probe.StepFail, probe.StepPass, probe.StepMissing},
		Runs: []probe.Run{{Start: t0, End: &end, AlreadyFailing: true, FailingSteps: 1}}, Blips: 2, Failed: true,
	}}
	b := &Bundle{State: State{ProbesConfigured: true, ExpiryConfigured: true}, Probes: FromProbeHistories(hist)}
	got := b.ProbeSource().Histories()
	want := hist[0]
	want.LiveURL, want.Blips, want.Runs[0].FailingSteps = "", 0, 0 // not analysis inputs: not kept
	if !reflect.DeepEqual(got, []probe.History{want}) {
		t.Errorf("probe history round trip:\n got %+v\nwant %+v", got, want)
	}

	findings := []expiry.Finding{{Kind: expiry.KindDomain, Subject: "shop.test", Expires: t0, Issued: t0.Add(-time.Hour), CheckedAt: end}}
	b.Expiries = FromExpiryFindings(findings)
	wantF := findings[0]
	wantF.Issued = time.Time{} // not an analysis input
	if got := b.ExpirySource().Findings(); !reflect.DeepEqual(got, []expiry.Finding{wantF}) {
		t.Errorf("expiry round trip: %+v, want %+v", got, wantF)
	}
}
