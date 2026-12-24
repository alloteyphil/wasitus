package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
)

const (
	defaultTimezone = "UTC"
	defaultLookback = 60 * time.Minute
	maxLookback     = 24 * time.Hour
)

// Config is the parsed contents of wasitus.yaml.
type Config struct {
	Timezone  string            `yaml:"timezone"`
	Lookback  time.Duration     `yaml:"lookback"`
	Sources   Sources           `yaml:"sources"`
	Services  map[string]string `yaml:"services"` // repository (owner/name) -> telemetry service name
	RulesFile string            `yaml:"rules_file"`
	// InternalHosts are extra host names of our own systems ("billing-db", or
	// ".corp.example" for a whole domain) whose failures are ours, not a
	// third party's. Service names, cluster names that start with one and
	// private IP addresses are already treated as ours.
	InternalHosts []string `yaml:"internal_hosts"`
	// Expiry lists certificates, domains and credentials to check (ADR-0014).
	Expiry *Expiry `yaml:"expiry"`
	// Probes lists provider endpoints whose probe results are read
	// (ADR-0015).
	Probes *Probes `yaml:"probes"`

	location *time.Location
	baseDir  string // directory of the config file; relative paths resolve against it
}

// Sources lists where wasitus reads events from. A nil source is not configured.
type Sources struct {
	SigNoz      *SigNoz      `yaml:"signoz"`
	Prometheus  *Prometheus  `yaml:"prometheus"`
	Loki        *Loki        `yaml:"loki"`
	GitHub      *GitHub      `yaml:"github"`
	ChangesFile string       `yaml:"changes_file"`
	StatusPages []StatusPage `yaml:"status_pages"`
}

// StatusPage is a provider's Atlassian Statuspage page, read for declared
// incidents (ADR-0013).
type StatusPage struct {
	Provider   string   `yaml:"provider"`   // name used in evidence
	URL        string   `yaml:"url"`        // the page; /api/v2/incidents.json is appended
	Hosts      []string `yaml:"hosts"`      // optional: hosts that are this provider
	Components []string `yaml:"components"` // optional: only incidents touching these are evidence
}

// Prometheus is any server with the Prometheus HTTP API, to read traffic and
// alert history from (ADR-0012). It gives no error messages, so verdicts that
// need to classify errors also need sources.signoz or sources.loki.
type Prometheus struct {
	URL            string     `yaml:"url"`
	BearerTokenEnv string     `yaml:"bearer_token_env"` // optional
	BasicAuth      *BasicAuth `yaml:"basic_auth"`       // optional; not with bearer_token_env
	ServiceLabel   string     `yaml:"service_label"`    // default "job"
	// Requests and Errors override the PromQL for request and 5xx counts per
	// service per bucket; both or neither, each using $bucket.
	Requests string `yaml:"requests"`
	Errors   string `yaml:"errors"`
	Alerts   *bool  `yaml:"alerts"` // read the ALERTS series; default true
}

// Loki is a Grafana Loki to read error logs from (ADR-0024). It gives no
// traffic, so a surge also needs sources.prometheus.
type Loki struct {
	URL            string     `yaml:"url"`
	Tenant         string     `yaml:"tenant"`           // optional, sent as X-Scope-OrgID
	BearerTokenEnv string     `yaml:"bearer_token_env"` // optional
	BasicAuth      *BasicAuth `yaml:"basic_auth"`       // optional; not with bearer_token_env
	ServiceLabel   string     `yaml:"service_label"`    // default "service_name"
	Query          string     `yaml:"query"`            // LogQL log query that selects errors
	// PeerField names the log field that holds the host or provider a failed
	// call went to. No default: a wrong field would blame a provider for our
	// failures.
	PeerField string `yaml:"peer_field"`
}

// BasicAuth is a user name and the environment variable holding the password.
type BasicAuth struct {
	Username    string `yaml:"username"`
	PasswordEnv string `yaml:"password_env"`
}

// Expiry is what to check for expiry. Only listed items are checked.
type Expiry struct {
	Certificates []string     `yaml:"certificates"` // host or host:port (443 by default)
	Domains      []string     `yaml:"domains"`      // looked up over RDAP (sent to rdap.org)
	Credentials  []Credential `yaml:"credentials"`
}

// Probes are synthetic dependency probes (ADR-0015): the history of a prober
// such as blackbox_exporter, read from sources.prometheus, and optional live
// requests sent when wasitus runs.
type Probes struct {
	// ProbeLabel is the label holding the probed target on probe_success;
	// default DefaultProbeLabel (blackbox_exporter's instance).
	ProbeLabel string `yaml:"probe_label"`
	// Range is the min_over_time range, a whole number of minutes, at least
	// 1m and at least twice the scrape interval; default DefaultProbeRange.
	Range   time.Duration `yaml:"range"`
	Targets []ProbeTarget `yaml:"targets"`
}

// ProbeTarget is one probed provider endpoint.
type ProbeTarget struct {
	Provider string `yaml:"provider"` // name used in evidence
	Target   string `yaml:"target"`   // the probe label's value, usually the probed URL
	// Hosts are host names that are this provider, to match failing calls;
	// default: the target URL's host. Lower case after validation.
	Hosts []string `yaml:"hosts"`
	// Live also sends one request now (evidence only), to LiveURL or, when
	// that is empty, to Target.
	Live    bool   `yaml:"live"`
	LiveURL string `yaml:"live_url"`
}

// URL is the address a live probe requests: LiveURL, or Target.
func (t ProbeTarget) URL() string {
	if t.LiveURL != "" {
		return t.LiveURL
	}
	return t.Target
}

const (
	// DefaultProbeLabel is blackbox_exporter's target label.
	DefaultProbeLabel = "instance"
	// DefaultProbeRange is the default probes.range.
	DefaultProbeRange = 2 * time.Minute
)

// Credential is a known expiry date for a key or token. Never the secret.
type Credential struct {
	Name    string `yaml:"name"`
	Expires string `yaml:"expires"` // a date (2026-12-05, midnight UTC) or an RFC 3339 time
	// ExpiresAt is Expires parsed by validation.
	ExpiresAt time.Time `yaml:"-"`
}

// AlertsEnabled reports whether Prometheus alerts go on the timeline.
func (p *Prometheus) AlertsEnabled() bool { return p.Alerts == nil || *p.Alerts }

// SigNoz is a SigNoz instance to read alerts, errors and traffic from.
type SigNoz struct {
	URL       string `yaml:"url"`
	APIKeyEnv string `yaml:"api_key_env"` // name of the env var holding the API key; optional
}

// GitHub is the set of repositories to read changes (PRs, deployments, releases) from.
type GitHub struct {
	TokenEnv string   `yaml:"token_env"` // name of the env var holding a read-only token
	Repos    []string `yaml:"repos"`
	// Environments are the deployment environments that are production.
	// Empty means every one without a non-production name (ADR-0022).
	Environments []string `yaml:"environments"`
	// Branches are branches whose merges reach production, besides each
	// repository's default branch.
	Branches []string `yaml:"branches"`
}

var (
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	repoPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	labelPattern   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	// logFieldPattern is a log field, as Loki or OpenTelemetry writes it
	// ("peer_service", "peer.service", "app.kubernetes.io/name").
	logFieldPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_./-]*$`)
)

// Load reads and validates the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return Parse(data, filepath.Dir(path))
}

// Parse decodes and validates a config. Relative paths inside it are resolved
// against baseDir. Unknown keys are rejected so typos do not pass silently.
func Parse(data []byte, baseDir string) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("config is empty")
		}
		return nil, fmt.Errorf("parse config: %w", err)
	}
	// A second YAML document (after ---) would otherwise be dropped silently.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("parse config: only one YAML document is allowed (found content after ---)")
	}
	c.baseDir = baseDir
	if c.Timezone == "" {
		c.Timezone = defaultTimezone
	}
	if c.Lookback == 0 {
		c.Lookback = defaultLookback
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// validate reports every problem at once so the user can fix them in one go.
func (c *Config) validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		add("timezone: unknown %q", c.Timezone)
	}
	c.location = loc

	if c.Lookback < 0 || c.Lookback > maxLookback {
		add("lookback must be between 0 and %s, got %s", maxLookback, c.Lookback)
	}

	s := c.Sources
	if s.SigNoz == nil && s.Prometheus == nil && s.Loki == nil && s.GitHub == nil && s.ChangesFile == "" && len(s.StatusPages) == 0 {
		add("no sources configured: set at least one of sources.signoz, sources.prometheus, sources.loki, sources.github, sources.changes_file or sources.status_pages")
	}
	if s.SigNoz != nil && s.Loki != nil {
		add("sources: set signoz or loki, not both (a failure read from both would count twice)")
	}
	seenProvider := map[string]bool{}
	for i, p := range s.StatusPages {
		name := strings.TrimSpace(p.Provider)
		switch {
		case name == "":
			add("sources.status_pages[%d].provider is required", i)
		case seenProvider[strings.ToLower(name)]:
			add("sources.status_pages: provider %q is listed twice", name)
		}
		seenProvider[strings.ToLower(name)] = true
		switch u, err := url.Parse(p.URL); {
		case p.URL == "":
			add("sources.status_pages[%d].url is required", i)
		case strings.Contains(p.URL, "@"):
			add("sources.status_pages[%d].url must not contain user info", i)
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			add("sources.status_pages[%d].url %q must be an http or https URL", i, p.URL)
		}
		for _, h := range p.Hosts {
			if t := strings.TrimSpace(h); t == "" || strings.ContainsAny(t, " \t/") {
				add("sources.status_pages[%d].hosts: %q is not a host name", i, h)
			}
		}
	}
	if p := s.Prometheus; p != nil {
		errs = append(errs, checkAPI("sources.prometheus", p.URL, p.BearerTokenEnv, p.BasicAuth)...)
		if p.ServiceLabel != "" && !labelPattern.MatchString(p.ServiceLabel) {
			add("sources.prometheus.service_label %q is not a Prometheus label name", p.ServiceLabel)
		}
		if (p.Requests == "") != (p.Errors == "") {
			add("sources.prometheus: set both requests and errors, or neither (they must count the same requests)")
		}
		for name, q := range map[string]string{"requests": p.Requests, "errors": p.Errors} {
			if q != "" && !strings.Contains(q, "$bucket") {
				add("sources.prometheus.%s must use $bucket for the bucket width, as in increase(x[$bucket])", name)
			}
		}
	}
	if l := s.Loki; l != nil {
		errs = append(errs, checkAPI("sources.loki", l.URL, l.BearerTokenEnv, l.BasicAuth)...)
		if hasControl(l.Tenant) {
			add("sources.loki.tenant must not contain control characters")
		}
		for _, f := range []struct{ name, value string }{{"service_label", l.ServiceLabel}, {"peer_field", l.PeerField}} {
			if f.value != "" && !logFieldPattern.MatchString(f.value) {
				add("sources.loki.%s %q is not the name of a log field", f.name, f.value)
			}
		}
	}
	if s.SigNoz != nil {
		if s.SigNoz.URL == "" {
			add("sources.signoz.url is required")
		} else if strings.Contains(s.SigNoz.URL, "@") {
			// Never echo the URL here: it may hold a password, and this
			// message goes to stderr. Credentials belong in api_key_env.
			add("sources.signoz.url must not contain user info (user:password@); put the API key in the variable named by api_key_env")
		} else if u, err := url.Parse(s.SigNoz.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			add("sources.signoz.url %q must be an http or https URL", s.SigNoz.URL)
		}
		if s.SigNoz.APIKeyEnv != "" && !envNamePattern.MatchString(s.SigNoz.APIKeyEnv) {
			add("sources.signoz.api_key_env %q is not a valid environment variable name", s.SigNoz.APIKeyEnv)
		}
	}
	if s.GitHub != nil {
		switch {
		case s.GitHub.TokenEnv == "":
			add("sources.github.token_env is required")
		case !envNamePattern.MatchString(s.GitHub.TokenEnv):
			add("sources.github.token_env %q is not a valid environment variable name", s.GitHub.TokenEnv)
		}
		if len(s.GitHub.Repos) == 0 {
			add("sources.github.repos must list at least one repository")
		}
		for _, r := range s.GitHub.Repos {
			if !repoPattern.MatchString(r) {
				add("sources.github.repos: %q is not in owner/name form", r)
			}
		}
	}
	if s.GitHub != nil {
		for _, l := range []struct {
			name string
			list []string
		}{{"environments", s.GitHub.Environments}, {"branches", s.GitHub.Branches}} {
			for i, v := range l.list {
				l.list[i] = strings.TrimSpace(v)
				if l.list[i] == "" || hasControl(v) {
					add("sources.github.%s: %q is not a name", l.name, v)
				}
			}
		}
	}
	byRepo := make(map[string]string, len(c.Services))
	for _, repo := range slices.Sorted(maps.Keys(c.Services)) {
		service := c.Services[repo]
		if prev, dup := byRepo[strings.ToLower(repo)]; dup && prev != service {
			add("services: %q is listed twice, with different letter case and services", repo)
		}
		byRepo[strings.ToLower(repo)] = service
		if !repoPattern.MatchString(repo) {
			add("services: %q is not in owner/name form", repo)
		}
		if service == "" {
			add("services: %q maps to an empty service name", repo)
		}
	}
	if e := c.Expiry; e != nil {
		for _, h := range e.Certificates {
			if t := strings.TrimSpace(h); t == "" || strings.ContainsAny(t, " \t/@") {
				add("expiry.certificates: %q is not a host or host:port", h)
			}
		}
		for _, d := range e.Domains {
			if t := strings.TrimSpace(d); t == "" || !strings.Contains(t, ".") || strings.ContainsAny(t, " \t/:@") {
				add("expiry.domains: %q is not a domain name", d)
			}
		}
		for i := range e.Credentials {
			cr := &e.Credentials[i]
			if strings.TrimSpace(cr.Name) == "" {
				add("expiry.credentials[%d].name is required", i)
			}
			t, err := parseDateOrTime(cr.Expires)
			if err != nil {
				add("expiry.credentials[%d].expires %q must be a date such as 2026-12-05 or an RFC 3339 time", i, cr.Expires)
			}
			cr.ExpiresAt = t
		}
	}
	for _, h := range c.InternalHosts {
		if t := strings.TrimSpace(h); t == "" || t == "." || strings.ContainsAny(t, " \t/") {
			add("internal_hosts: %q is not a host name or .domain", h)
		}
	}
	if p := c.Probes; p != nil {
		errs = append(errs, p.validate()...)
	}
	return errors.Join(errs...)
}

// checkAPI checks the address and the credentials of an HTTP API. name is the
// block they are in. A URL with user info is never echoed: it may hold a
// password, and the message goes to stderr.
func checkAPI(name, rawURL, bearerTokenEnv string, basic *BasicAuth) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(name+format, args...)) }
	switch {
	case rawURL == "":
		add(".url is required")
	case strings.Contains(rawURL, "@"):
		add(".url must not contain user info (user:password@); use basic_auth or bearer_token_env")
	default:
		if u, err := url.Parse(rawURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			add(".url %q must be an http or https URL", rawURL)
		}
	}
	if bearerTokenEnv != "" && !envNamePattern.MatchString(bearerTokenEnv) {
		add(".bearer_token_env %q is not a valid environment variable name", bearerTokenEnv)
	}
	if basic == nil {
		return errs
	}
	if bearerTokenEnv != "" {
		add(": set bearer_token_env or basic_auth, not both")
	}
	if basic.Username == "" {
		add(".basic_auth.username is required")
	}
	if !envNamePattern.MatchString(basic.PasswordEnv) {
		add(".basic_auth.password_env %q is not a valid environment variable name", basic.PasswordEnv)
	}
	return errs
}

// validate applies the probes defaults and checks the block (ADR-0015).
func (p *Probes) validate() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if p.ProbeLabel == "" {
		p.ProbeLabel = DefaultProbeLabel
	}
	if !labelPattern.MatchString(p.ProbeLabel) {
		add("probes.probe_label %q is not a Prometheus label name", p.ProbeLabel)
	}
	if p.Range == 0 {
		p.Range = DefaultProbeRange
	}
	if p.Range < time.Minute || p.Range%time.Minute != 0 || p.Range > maxLookback {
		add("probes.range must be a whole number of minutes, at least 1m and at most %s, got %s", maxLookback, p.Range)
	}
	if len(p.Targets) == 0 {
		add("probes.targets must list at least one target")
	}
	type pair struct{ provider, target string }
	seen := map[pair]bool{}
	for i := range p.Targets {
		t := &p.Targets[i]
		t.Provider = strings.TrimSpace(t.Provider)
		switch {
		case t.Provider == "":
			add("probes.targets[%d].provider is required", i)
		case hasControl(t.Provider):
			add("probes.targets[%d].provider must not contain control characters", i)
		}
		switch {
		case strings.TrimSpace(t.Target) == "":
			add("probes.targets[%d].target is required", i)
		case hasControl(t.Target):
			add("probes.targets[%d].target must not contain control characters", i)
		}
		k := pair{strings.ToLower(t.Provider), t.Target}
		if seen[k] {
			add("probes.targets: provider %q with target %q is listed twice", t.Provider, t.Target)
		}
		seen[k] = true
		for j, h := range t.Hosts {
			h = strings.ToLower(strings.TrimSpace(h))
			if h == "" || strings.ContainsAny(h, " \t/") || hasControl(h) {
				add("probes.targets[%d].hosts: %q is not a host name", i, t.Hosts[j])
			}
			t.Hosts[j] = h
		}
		if len(t.Hosts) == 0 {
			if u, err := url.Parse(t.Target); err == nil && u.Hostname() != "" {
				t.Hosts = []string{strings.ToLower(u.Hostname())}
			}
		}
		// live_url is checked whenever it is set, so a mistake does not wait
		// until live is turned on; the target only when it will be probed.
		if t.Live || t.LiveURL != "" {
			switch u, err := url.Parse(t.URL()); {
			case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
				add("probes.targets[%d]: live probes need an http or https URL; set live_url when the target is not one", i)
			case u.User != nil:
				// Never echo the URL: it may hold a password.
				add("probes.targets[%d]: the live probe URL must not contain user info (live probes send no credentials)", i)
			}
		}
	}
	return errs
}

// hasControl reports whether s contains a control character.
func hasControl(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

// parseDateOrTime reads 2006-01-02 (midnight UTC) or an RFC 3339 time.
func parseDateOrTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	return t.UTC(), err
}

// Location is the time zone used to read and display times.
func (c *Config) Location() *time.Location { return c.location }

// ChangesFilePath is the changes file path resolved against the config file's
// directory, or "" if no changes file is configured.
func (c *Config) ChangesFilePath() string { return c.resolve(c.Sources.ChangesFile) }

// RulesFilePath is the optional user fingerprint rules file path resolved
// against the config file's directory, or "" if not configured.
func (c *Config) RulesFilePath() string { return c.resolve(c.RulesFile) }

// ServiceFor returns the telemetry service name mapped to a repository, or
// "". Letter case is ignored, as GitHub ignores it in repository names.
func (c *Config) ServiceFor(repo string) string {
	if s, ok := c.Services[repo]; ok {
		return s
	}
	for r, s := range c.Services {
		if strings.EqualFold(r, repo) {
			return s // validate allows only one service per name
		}
	}
	return ""
}

// UnlistedServices returns, sorted, the repositories under services that
// sources.github.repos does not list: likely a typo, because no change is
// read from them. It is empty when GitHub is not configured.
func (c *Config) UnlistedServices() []string {
	if c.Sources.GitHub == nil {
		return nil
	}
	var out []string
	for _, r := range slices.Sorted(maps.Keys(c.Services)) {
		if !slices.ContainsFunc(c.Sources.GitHub.Repos, func(l string) bool { return strings.EqualFold(l, r) }) {
			out = append(out, r)
		}
	}
	return out
}

func (c *Config) resolve(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.baseDir, p)
}

// Secret reads a secret from the named environment variable using lookup
// (normally os.LookupEnv). Secrets are never stored on Config, so they cannot
// leak through logging or rendering of the config.
func Secret(envName string, lookup func(string) (string, bool)) (string, error) {
	v, ok := lookup(envName)
	if !ok || v == "" {
		return "", fmt.Errorf("environment variable %s is not set", envName)
	}
	return v, nil
}
