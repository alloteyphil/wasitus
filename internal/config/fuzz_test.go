package config

import (
	"testing"
	"time"
)

// FuzzParse checks that Parse never panics on any input, and that every
// config it accepts satisfies its own validation rules.
func FuzzParse(f *testing.F) {
	f.Add([]byte(fullConfig))
	f.Add([]byte(""))
	f.Add([]byte("timezone: UTC\nsources:\n  changes_file: c.yaml\n"))
	f.Add([]byte("sources:\n  signoz:\n    url: https://admin:hunter2@signoz.example\n"))
	f.Add([]byte("sources:\n  changes_file: a.yaml\n---\nsources:\n  changes_file: b.yaml\n"))
	f.Add([]byte("lookback: 48h\nsources:\n  github:\n    token_env: T\n    repos: [a/b]\n"))
	f.Add([]byte("internal_hosts: [\" \", .corp.example]\nsources:\n  changes_file: c.yaml\n"))
	f.Add([]byte("sources: [not, a, map]"))
	f.Add([]byte("sources:\n  loki:\n    url: http://l\n    tenant: 12\n    basic_auth: {username: u, password_env: P}\n    peer_field: peer.service\n    query: '{a=\"b\"}'\n"))
	f.Add([]byte("&a [*a]"))
	f.Add([]byte("sources:\n  prometheus:\n    url: http://p\nprobes:\n  probe_label: instance\n  range: 2m\n  targets:\n    - {provider: mockpay, target: \"https://api.mockpay.example/v1/ping\", live: true}\n    - {provider: smsgw, target: smsgw, hosts: [api.smsgw.example], live: true, live_url: \"http://x\"}\n"))
	f.Add([]byte("sources:\n  changes_file: c.yaml\nprobes:\n  range: 90s\n  targets: [{provider: \"\", target: \"a\\\"b\\\\\"}]\n"))
	f.Add([]byte("sources:\n  changes_file: c.yaml\nprobes: {targets: [{provider: p, target: t}, {provider: P, target: t}]}\n"))
	f.Add([]byte("sources:\n  changes_file: c.yaml\nprobes: [not, a, map]\n"))

	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := Parse(data, "/base")
		if err != nil {
			if c != nil {
				t.Fatalf("Parse returned a config with an error: %v", err)
			}
			return
		}
		if c.Location() == nil {
			t.Fatal("accepted config has no location")
		}
		if c.Lookback < 0 || c.Lookback > 24*time.Hour {
			t.Fatalf("accepted lookback %s out of range", c.Lookback)
		}
		if s := c.Sources; s.SigNoz == nil && s.Prometheus == nil && s.Loki == nil && s.GitHub == nil && s.ChangesFile == "" && len(s.StatusPages) == 0 {
			t.Fatal("accepted a config with no sources")
		}
		if s := c.Sources; s.SigNoz != nil && s.Loki != nil {
			t.Fatal("accepted two error sources")
		}
		if p := c.Probes; p != nil {
			if p.Range < time.Minute || p.Range%time.Minute != 0 || p.ProbeLabel == "" || len(p.Targets) == 0 {
				t.Fatalf("accepted probes %+v", p)
			}
			for _, tg := range p.Targets {
				if tg.Provider == "" || tg.Target == "" {
					t.Fatalf("accepted probe target %+v", tg)
				}
			}
		}
	})
}
