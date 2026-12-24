package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const fullConfig = `
timezone: Africa/Accra
lookback: 30m
sources:
  changes_file: notes/changes.yaml
  signoz:
    url: http://localhost:8080
    api_key_env: SIGNOZ_API_KEY
  github:
    token_env: GITHUB_TOKEN
    repos: [alloteyphil/wasitus]
services:
  alloteyphil/wasitus: orders-service
rules_file: rules/custom.yaml
internal_hosts: [billing-db, .corp.example]
`

func TestParseFullConfig(t *testing.T) {
	c, err := Parse([]byte(fullConfig), "/etc/wasitus")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got := c.Location().String(); got != "Africa/Accra" {
		t.Errorf("Location() = %q, want Africa/Accra", got)
	}
	if got := strings.Join(c.InternalHosts, ","); got != "billing-db,.corp.example" {
		t.Errorf("InternalHosts = %q", got)
	}
	if c.Lookback != 30*time.Minute {
		t.Errorf("Lookback = %s, want 30m", c.Lookback)
	}
	if got, want := c.ChangesFilePath(), filepath.Join("/etc/wasitus", "notes/changes.yaml"); got != want {
		t.Errorf("ChangesFilePath() = %q, want %q", got, want)
	}
	if got, want := c.RulesFilePath(), filepath.Join("/etc/wasitus", "rules/custom.yaml"); got != want {
		t.Errorf("RulesFilePath() = %q, want %q", got, want)
	}
	if c.Sources.SigNoz == nil || c.Sources.SigNoz.URL != "http://localhost:8080" {
		t.Errorf("Sources.SigNoz = %+v", c.Sources.SigNoz)
	}
	if c.Sources.GitHub == nil || c.Sources.GitHub.Repos[0] != "alloteyphil/wasitus" {
		t.Errorf("Sources.GitHub = %+v", c.Sources.GitHub)
	}
	if got := c.ServiceFor("alloteyphil/wasitus"); got != "orders-service" {
		t.Errorf("ServiceFor() = %q, want orders-service", got)
	}
	if got := c.ServiceFor("someone/else"); got != "" {
		t.Errorf("ServiceFor(unmapped) = %q, want empty", got)
	}
}

func TestParsePrometheus(t *testing.T) {
	c, err := Parse([]byte(`sources:
  prometheus:
    url: https://prometheus-prod.grafana.example/api/prom
    basic_auth: {username: "123456", password_env: PROM_PASSWORD}
    service_label: service_name
    requests: sum by (service_name) (increase(http_requests_total[$bucket]))
    errors: sum by (service_name) (increase(http_requests_total{code=~"5.."}[$bucket]))
    alerts: false
`), ".")
	if err != nil {
		t.Fatal(err)
	}
	p := c.Sources.Prometheus
	if p == nil || p.BasicAuth.Username != "123456" || p.ServiceLabel != "service_name" || p.AlertsEnabled() {
		t.Errorf("Prometheus = %+v", p)
	}

	c, err = Parse([]byte("sources:\n  prometheus:\n    url: http://localhost:9090\n"), ".")
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Sources.Prometheus; !p.AlertsEnabled() || p.ServiceLabel != "" || p.Requests != "" {
		t.Errorf("defaults = %+v (empty label and queries mean the collector's defaults)", p)
	}
}

func TestParseLoki(t *testing.T) {
	c, err := Parse([]byte(`sources:
  loki:
    url: https://logs-prod.grafana.example
    tenant: 123456
    basic_auth: {username: "123456", password_env: LOKI_PASSWORD}
    service_label: k8s.app
    query: '{env="prod"} | detected_level="error"'
    peer_field: peer.service
  prometheus:
    url: http://localhost:9090
`), ".")
	if err != nil {
		t.Fatal(err)
	}
	want := Loki{URL: "https://logs-prod.grafana.example", Tenant: "123456", BasicAuth: &BasicAuth{Username: "123456", PasswordEnv: "LOKI_PASSWORD"},
		ServiceLabel: "k8s.app", Query: `{env="prod"} | detected_level="error"`, PeerField: "peer.service"}
	if l := c.Sources.Loki; l == nil || !reflect.DeepEqual(*l, want) {
		t.Errorf("Loki = %+v, want %+v", l, want)
	}

	// Loki alone is a source; everything but the URL has a default.
	c, err = Parse([]byte("sources:\n  loki:\n    url: http://localhost:3100\n"), ".")
	if err != nil || *c.Sources.Loki != (Loki{URL: "http://localhost:3100"}) {
		t.Errorf("Loki = %+v, %v (empty fields mean the collector's defaults)", c, err)
	}
}

func TestParseExpiry(t *testing.T) {
	c, err := Parse([]byte("sources:\n  changes_file: c.yaml\nexpiry:\n  certificates: [api.mockpay.example, \"localhost:8443\"]\n  domains: [mockpay.example]\n  credentials:\n    - {name: mockpay API key, expires: 2026-12-05}\n    - {name: token, expires: \"2026-12-05T10:00:00Z\"}\n"), ".")
	if err != nil {
		t.Fatal(err)
	}
	e := c.Expiry
	if len(e.Certificates) != 2 || e.Domains[0] != "mockpay.example" || len(e.Credentials) != 2 {
		t.Fatalf("Expiry = %+v", e)
	}
	if !e.Credentials[0].ExpiresAt.Equal(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)) ||
		!e.Credentials[1].ExpiresAt.Equal(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("credential dates = %v, %v", e.Credentials[0].ExpiresAt, e.Credentials[1].ExpiresAt)
	}
}

func TestParseDefaults(t *testing.T) {
	// "/abs/changes.yaml" is absolute on Linux and macOS but not on Windows,
	// which needs a drive letter. t.TempDir() is absolute on every OS.
	abs := filepath.Join(t.TempDir(), "changes.yaml")
	c, err := Parse([]byte("sources:\n  changes_file: '"+abs+"'\n"), "/ignored")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if c.Location() != time.UTC {
		t.Errorf("Location() = %v, want UTC", c.Location())
	}
	if c.Lookback != 60*time.Minute {
		t.Errorf("Lookback = %s, want 60m", c.Lookback)
	}
	if got := c.ChangesFilePath(); got != abs {
		t.Errorf("ChangesFilePath() = %q, absolute path should be kept", got)
	}
	if got := c.RulesFilePath(); got != "" {
		t.Errorf("RulesFilePath() = %q, want empty when unset", got)
	}
	absRules := filepath.Join(t.TempDir(), "rules.yaml")
	c2, err := Parse([]byte("sources:\n  changes_file: '"+abs+"'\nrules_file: '"+absRules+"'\n"), "/ignored")
	if err != nil {
		t.Fatalf("Parse(abs rules_file) error = %v", err)
	}
	if got := c2.RulesFilePath(); got != absRules {
		t.Errorf("RulesFilePath() = %q, absolute path should be kept", got)
	}
}

// Review regression: an @ in a live URL's path or query is not user info.
func TestParseProbesAtInPath(t *testing.T) {
	_, err := Parse([]byte("sources:\n  changes_file: c.yaml\nprobes:\n  targets:\n"+
		"    - {provider: p, target: \"https://api.p.example/@v1/ping?owner=ops@p.example\", live: true}\n"), ".")
	if err != nil {
		t.Fatalf("Parse() error = %v, want an @ in the path or query accepted", err)
	}
}

func TestParseProbes(t *testing.T) {
	c, err := Parse([]byte(`sources:
  prometheus:
    url: http://prometheus:9090
probes:
  targets:
    - provider: mockpay
      target: https://API.mockpay.example/v1/ping
      live: true
    - provider: smsgw
      target: smsgw-health
      hosts: [" API.SMSGW.example "]
      live: true
      live_url: https://api.smsgw.example/health
`), ".")
	if err != nil {
		t.Fatal(err)
	}
	p := c.Probes
	if p == nil || p.ProbeLabel != "instance" || p.Range != 2*time.Minute || len(p.Targets) != 2 {
		t.Fatalf("Probes = %+v, want the defaults and two targets", p)
	}
	mp, sg := p.Targets[0], p.Targets[1]
	if strings.Join(mp.Hosts, ",") != "api.mockpay.example" || mp.URL() != mp.Target {
		t.Errorf("mockpay = %+v, want hosts from the target URL and the target as live URL", mp)
	}
	if strings.Join(sg.Hosts, ",") != "api.smsgw.example" || sg.URL() != "https://api.smsgw.example/health" {
		t.Errorf("smsgw = %+v, want its own hosts, lower case, and live_url", sg)
	}

	c, err = Parse([]byte("sources:\n  changes_file: c.yaml\nprobes:\n  probe_label: target\n  range: 5m\n  targets: [{provider: p, target: not-a-url}]\n"), ".")
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Probes; p.ProbeLabel != "target" || p.Range != 5*time.Minute || len(p.Targets[0].Hosts) != 0 {
		t.Errorf("Probes = %+v, want label target, range 5m and no hosts for a non-URL target", p)
	}
}

func TestParseErrors(t *testing.T) {
	const ok = "sources:\n  changes_file: c.yaml\n"
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"empty", "", []string{"config is empty"}},
		{"typo in key", "sorces:\n  changes_file: c.yaml\n", []string{"field sorces not found"}},
		{"unknown timezone", "timezone: Mars/Base\n" + ok, []string{`timezone: unknown "Mars/Base"`}},
		{"negative lookback", "lookback: -5m\n" + ok, []string{"lookback must be between"}},
		{"lookback too long", "lookback: 48h\n" + ok, []string{"lookback must be between"}},
		{"no sources", "timezone: UTC\n", []string{"no sources configured"}},
		{"signoz without url", "sources:\n  signoz:\n    api_key_env: K\n", []string{"sources.signoz.url is required"}},
		{"signoz bad scheme", "sources:\n  signoz:\n    url: ftp://x\n", []string{"must be an http or https URL"}},
		{"signoz url with user info", "sources:\n  signoz:\n    url: https://admin:hunter2@signoz.example\n", []string{"must not contain user info"}},
		{"signoz bad env name", "sources:\n  signoz:\n    url: http://x\n    api_key_env: my-key\n", []string{"not a valid environment variable name"}},
		{"prometheus without url", "sources:\n  prometheus:\n    service_label: app\n", []string{"sources.prometheus.url is required"}},
		{"prometheus bad scheme", "sources:\n  prometheus:\n    url: unix:///prom\n", []string{"sources.prometheus.url", "http or https"}},
		{"prometheus url with user info", "sources:\n  prometheus:\n    url: https://123:hunter2@prom.example\n", []string{"must not contain user info"}},
		{"prometheus bad token env", "sources:\n  prometheus:\n    url: http://p\n    bearer_token_env: prom-token\n", []string{"bearer_token_env"}},
		{"prometheus two auths", "sources:\n  prometheus:\n    url: http://p\n    bearer_token_env: T\n    basic_auth: {username: u, password_env: P}\n", []string{"not both"}},
		{"prometheus basic auth incomplete", "sources:\n  prometheus:\n    url: http://p\n    basic_auth: {password_env: p-w}\n", []string{"username is required", "password_env"}},
		{"prometheus bad label", "sources:\n  prometheus:\n    url: http://p\n    service_label: service.name\n", []string{"not a Prometheus label name"}},
		{"prometheus one query", "sources:\n  prometheus:\n    url: http://p\n    requests: sum(increase(x[$bucket]))\n", []string{"both requests and errors"}},
		{"prometheus no placeholder", "sources:\n  prometheus:\n    url: http://p\n    requests: sum(increase(x[5m]))\n    errors: sum(increase(y[$bucket]))\n", []string{"requests must use $bucket"}},
		{"loki without url", "sources:\n  loki:\n    tenant: a\n", []string{"sources.loki.url is required"}},
		{"loki bad scheme", "sources:\n  loki:\n    url: loki:3100\n", []string{"sources.loki.url", "http or https"}},
		{"loki url with user info", "sources:\n  loki:\n    url: https://123:hunter2@logs.example\n", []string{"sources.loki.url must not contain user info"}},
		{"loki two auths", "sources:\n  loki:\n    url: http://l\n    bearer_token_env: T\n    basic_auth: {username: u, password_env: P}\n", []string{"sources.loki: set bearer_token_env or basic_auth, not both"}},
		{"loki basic auth incomplete", "sources:\n  loki:\n    url: http://l\n    basic_auth: {password_env: p-w}\n", []string{"sources.loki.basic_auth.username is required", "sources.loki.basic_auth.password_env"}},
		{"loki bad token env", "sources:\n  loki:\n    url: http://l\n    bearer_token_env: loki-token\n", []string{"sources.loki.bearer_token_env"}},
		{"loki tenant control", "sources:\n  loki:\n    url: http://l\n    tenant: \"a\\nb\"\n", []string{"sources.loki.tenant must not contain control"}},
		{"loki fields that are not names", "sources:\n  loki:\n    url: http://l\n    service_label: \"{app}\"\n    peer_field: \" \"\n", []string{`sources.loki.service_label "{app}"`, `sources.loki.peer_field " "`}},
		{"loki and signoz", "sources:\n  loki:\n    url: http://l\n  signoz:\n    url: http://s\n", []string{"set signoz or loki, not both"}},
		{"status page without provider", "sources:\n  status_pages:\n    - url: https://status.x\n", []string{"status_pages[0].provider is required"}},
		{"status page without url", "sources:\n  status_pages:\n    - provider: x\n", []string{"status_pages[0].url is required"}},
		{"status page bad url", "sources:\n  status_pages:\n    - {provider: x, url: \"file:///etc\"}\n", []string{"must be an http or https URL"}},
		{"status page user info", "sources:\n  status_pages:\n    - {provider: x, url: \"https://u:hunter2@status.x\"}\n", []string{"must not contain user info"}},
		{"status page twice", "sources:\n  status_pages:\n    - {provider: X, url: \"https://a\"}\n    - {provider: x, url: \"https://b\"}\n", []string{`provider "x" is listed twice`}},
		{"status page bad host", "sources:\n  status_pages:\n    - {provider: x, url: \"https://a\", hosts: [\"api.x/v1\"]}\n", []string{"is not a host name"}},
		{"expiry bad certificate", ok + "expiry:\n  certificates: [\"https://api.x/\"]\n", []string{"expiry.certificates"}},
		{"expiry bad domain", ok + "expiry:\n  domains: [localhost]\n", []string{"expiry.domains: \"localhost\""}},
		{"expiry credential incomplete", ok + "expiry:\n  credentials:\n    - name: \"\"\n", []string{"credentials[0].name is required", `credentials[0].expires "" must be a date`}},
		{"expiry credential bad date", ok + "expiry:\n  credentials:\n    - {name: k, expires: soon}\n", []string{`expiry.credentials[0].expires "soon" must be a date`}},
		{"github without token", "sources:\n  github:\n    repos: [a/b]\n", []string{"sources.github.token_env is required"}},
		{"github without repos", "sources:\n  github:\n    token_env: T\n", []string{"must list at least one repository"}},
		{"github bad repo", "sources:\n  github:\n    token_env: T\n    repos: [wasitus]\n", []string{`"wasitus" is not in owner/name form`}},
		{"bad service key", ok + "services:\n  orders: orders-service\n", []string{`services: "orders" is not in owner/name form`}},
		{"empty service name", ok + "services:\n  a/b: \"\"\n", []string{"maps to an empty service name"}},
		{"blank internal host", ok + "internal_hosts: [\" \"]\n", []string{"internal_hosts"}},
		{"internal host with a path", ok + "internal_hosts: [billing/api]\n", []string{`internal_hosts: "billing/api"`}},
		{"probes bad label", ok + "probes:\n  probe_label: probe.target\n  targets: [{provider: p, target: t}]\n", []string{"probes.probe_label"}},
		{"probes range in seconds", ok + "probes:\n  range: 90s\n  targets: [{provider: p, target: t}]\n", []string{"probes.range must be a whole number of minutes"}},
		{"probes range too short", ok + "probes:\n  range: 30s\n  targets: [{provider: p, target: t}]\n", []string{"probes.range"}},
		{"probes negative range", ok + "probes:\n  range: -2m\n  targets: [{provider: p, target: t}]\n", []string{"probes.range"}},
		{"probes no targets", ok + "probes:\n  range: 2m\n", []string{"probes.targets must list at least one target"}},
		{"probe without provider", ok + "probes:\n  targets: [{target: t}]\n", []string{"targets[0].provider is required"}},
		{"probe without target", ok + "probes:\n  targets: [{provider: p, target: \" \"}]\n", []string{"targets[0].target is required"}},
		{"probe target control", ok + "probes:\n  targets: [{provider: p, target: \"a\\nb\"}]\n", []string{"targets[0].target must not contain control"}},
		{"probe provider control", ok + "probes:\n  targets: [{provider: \"p\\tq\", target: t}]\n", []string{"targets[0].provider must not contain control"}},
		{"probe twice", ok + "probes:\n  targets: [{provider: P, target: t}, {provider: p, target: t}]\n", []string{"is listed twice"}},
		{"probe bad host", ok + "probes:\n  targets: [{provider: p, target: t, hosts: [\"a/b\"]}]\n", []string{"targets[0].hosts"}},
		{"live probe not a url", ok + "probes:\n  targets: [{provider: p, target: mockpay-ping, live: true}]\n", []string{"live probes need an http or https URL"}},
		{"live probe user info", ok + "probes:\n  targets: [{provider: p, target: t, live: true, live_url: \"https://u:hunter2@x\"}]\n", []string{"must not contain user info"}},
		{"live_url checked when live is off", ok + "probes:\n  targets: [{provider: p, target: t, live_url: \"ftp://x\"}]\n", []string{"live probes need an http or https URL"}},
		{"live_url user info when live is off", ok + "probes:\n  targets: [{provider: p, target: t, live_url: \"https://u:hunter2@x\"}]\n", []string{"must not contain user info"}},
		{"second yaml document", ok + "---\nlookback: 5m\n", []string{"only one YAML document"}},
		{"several problems at once", "timezone: Mars/Base\nlookback: 48h\n", []string{"timezone", "lookback", "no sources"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml), ".")
			if err == nil {
				t.Fatal("Parse() error = nil, want an error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("Parse() error = %q, want it to contain %q", err, w)
				}
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("Parse() error leaks a password: %q", err)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wasitus.yaml")
	if err := os.WriteFile(path, []byte("sources:\n  changes_file: changes.yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got, want := c.ChangesFilePath(), filepath.Join(dir, "changes.yaml"); got != want {
		t.Errorf("ChangesFilePath() = %q, want %q (relative to the config file)", got, want)
	}

	if _, err := Load(filepath.Join(dir, "missing.yaml")); err == nil || !strings.Contains(err.Error(), "read config") {
		t.Errorf("Load(missing) error = %v, want a read error", err)
	}
}

func TestLoadShippedConfigs(t *testing.T) {
	for _, path := range []string{
		"../../examples/wasitus.example.yaml",
		"../../demo/wasitus.lab.yaml",
		"../../demo/wasitus.lab-prometheus.yaml",
	} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			if _, err := Load(path); err != nil {
				t.Fatalf("Load(%s) error = %v", path, err)
			}
		})
	}
}

func TestSecret(t *testing.T) {
	env := map[string]string{"SET": "s3cret", "EMPTY": ""}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }

	if got, err := Secret("SET", lookup); err != nil || got != "s3cret" {
		t.Errorf("Secret(SET) = %q, %v", got, err)
	}
	for _, name := range []string{"EMPTY", "MISSING"} {
		_, err := Secret(name, lookup)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("Secret(%s) error = %v, want it to name the variable", name, err)
		}
	}
}

func TestServicesIgnoreLetterCase(t *testing.T) {
	c, err := Parse([]byte(`
sources:
  github:
    token_env: T
    repos: [Acme/Orders]
    environments: [" live "]
    branches: [release]
services: {acme/orders: orders-service, acme/wallett: wallet-service}
`), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ServiceFor("Acme/Orders"); got != "orders-service" {
		t.Errorf("ServiceFor() = %q, want orders-service", got)
	}
	if got := strings.Join(c.UnlistedServices(), ","); got != "acme/wallett" {
		t.Errorf("UnlistedServices() = %q, want acme/wallett", got)
	}
	if got := c.Sources.GitHub.Environments[0]; got != "live" {
		t.Errorf("environment = %q, want it trimmed", got)
	}
	c.Sources.GitHub = nil // the mapping is then only a list of our services
	if got := c.UnlistedServices(); got != nil {
		t.Errorf("UnlistedServices() without GitHub = %v, want none", got)
	}

	for want, file := range map[string]string{
		"different letter case": "sources: {changes_file: c.yaml}\nservices: {acme/orders: a, Acme/Orders: b}",
		"is not a name":         "sources: {github: {token_env: T, repos: [a/b], branches: ['']}}",
	} {
		if _, err := Parse([]byte(file), ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%s) = %v, want an error with %q", file, err, want)
		}
	}
}

// TestGitHubNameErrorsKeepTheirOrder: the same bad config gives the same
// message on every run.
func TestGitHubNameErrorsKeepTheirOrder(t *testing.T) {
	for range 50 {
		_, err := Parse([]byte("sources: {github: {token_env: T, repos: [a/b], branches: [''], environments: ['']}}"), "")
		if err == nil {
			t.Fatal("Parse() accepted empty names")
		}
		env, branch := strings.Index(err.Error(), "github.environments"), strings.Index(err.Error(), "github.branches")
		if env < 0 || branch < env {
			t.Fatalf("error %q, want environments and then branches", err)
		}
	}
}
