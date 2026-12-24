package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/collector/changesfile"
	"github.com/alloteyphil/wasitus/internal/collector/expiry"
	"github.com/alloteyphil/wasitus/internal/collector/github"
	"github.com/alloteyphil/wasitus/internal/collector/loki"
	"github.com/alloteyphil/wasitus/internal/collector/probe"
	"github.com/alloteyphil/wasitus/internal/collector/prometheus"
	"github.com/alloteyphil/wasitus/internal/collector/signoz"
	"github.com/alloteyphil/wasitus/internal/collector/statuspage"
	"github.com/alloteyphil/wasitus/internal/config"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/redact"
	"github.com/alloteyphil/wasitus/internal/render"
)

func runTimeline(args []string, stdout, stderr io.Writer, now time.Time) int {
	fs := flag.NewFlagSet("wasitus timeline", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "wasitus.yaml", "path to the config file")
	fromFlag := fs.String("from", "", "start of the incident window (required)")
	toFlag := fs.String("to", "now", "end of the incident window")
	timeout := fs.Duration("timeout", time.Minute, "maximum time to spend collecting")
	formatFlag := fs.String("format", string(render.FormatTable), "output format: table, markdown, json, or slack")
	noRedact := fs.Bool("no-redact", false, "do not redact the output: show emails, phone and card numbers, tokens and other known secret patterns")
	bundlePath := fs.String("bundle", "", "also write an evidence bundle to this file; known patterns are always redacted in it, but names and your rules_file are not: read it before you share it")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "wasitus timeline: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if *fromFlag == "" {
		fmt.Fprintln(stderr, "wasitus timeline: --from is required")
		return exitUsage
	}
	format, err := render.ParseFormat(*formatFlag)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus timeline: --format: %v\n", err)
		return exitUsage
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus: %v\n", err)
		return exitError
	}

	from, err := event.ParseTime(*fromFlag, cfg.Location(), now)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus timeline: --from: %v\n", err)
		return exitUsage
	}
	to, err := event.ParseTime(*toFlag, cfg.Location(), now)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus timeline: --to: %v\n", err)
		return exitUsage
	}
	win, err := event.NewWindow(from, to)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus timeline: %v\n", err)
		return exitUsage
	}

	userRules, err := loadUserRules(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus: %v\n", err)
		return exitError
	}

	built, err := buildCollectors(cfg, os.LookupEnv, now)
	if err != nil {
		fmt.Fprintf(stderr, "wasitus: %v\n", err)
		return exitError
	}
	collectors := built.collectors

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	res := collector.Run(ctx, win.WithLookback(cfg.Lookback), collectors)

	var analysis analysisResult
	src := built.analysisSources(res.Failures)
	st := newRunState(cfg, built, res.Failures)
	ac := newAnalysisConfig(cfg)
	var rec *recorder
	analyzed := src
	if *bundlePath != "" {
		rec = &recorder{}
		analyzed = rec.wrap(src)
	}
	due := shouldAnalyze(src, st)
	ran := due && ctx.Err() == nil
	if ran {
		analysis = analyzeIncident(ctx, analyzed, st, ac, userRules, win, res.Events)
	} else if due {
		// With the collection failures, so a bundle records it too.
		res.Failures = append(res.Failures, collector.Failure{Collector: "analysis",
			Err: fmt.Errorf("no verdict: the run stopped before it could start (--timeout is %s): %w", *timeout, ctx.Err())})
	}

	var warnings []string
	for _, r := range cfg.UnlistedServices() {
		warnings = append(warnings, fmt.Sprintf("config: services lists %s, but sources.github.repos does not, so no changes are read from it (its service name still counts as one of our hosts)", r))
	}
	for _, c := range collectors {
		if wr, ok := c.(warningReporter); ok {
			appendPrefixed(&warnings, c.Name()+": ", wr.Warnings())
		}
	}
	warnings = append(warnings, analysis.Warnings...)
	warnings = dedupeStrings(warnings)

	failures := make([]error, 0, len(res.Failures)+len(analysis.Failures))
	for _, f := range res.Failures {
		failures = append(failures, f)
	}
	failures = append(failures, analysis.Failures...)

	var redactor *redact.Redactor
	if !*noRedact {
		redactor = redact.New()
	}

	err = render.Render(stdout, format, render.Timeline{
		Window:      win,
		Lookback:    cfg.Lookback,
		Location:    cfg.Location(),
		Events:      res.Events,
		ErrorGroups: analysis.ErrorGroups,
		Verdict:     analysis.Verdict,
		Warnings:    warnings,
		Redactor:    redactor,
	})
	if err != nil {
		fmt.Fprintf(stderr, "wasitus: write output: %v\n", err)
		return exitError
	}
	for _, w := range warnings {
		printLine(stderr, "warning: ", redactor.String(w))
	}
	for _, f := range failures {
		printLine(stderr, "warning: ", redactor.String(f.Error()))
	}
	if *bundlePath != "" {
		b := newBundle(bundleRun{
			win: win, ac: ac, now: now, src: src, st: st, analysisRan: ran, rec: rec, events: res.Events, userRules: userRules,
			analysis: analysis, failures: res.Failures,
		})
		w, err := writeBundle(*bundlePath, b, userRules)
		if err != nil {
			// The bundle asked for was not produced: that wins over exitPartial.
			printLine(stderr, "wasitus: write bundle: ", err.Error())
			return exitError
		}
		if w != "" {
			printLine(stderr, "warning: ", w)
		}
		if b.Header.RulesFile {
			printLine(stderr, "warning: ", rulesInBundle)
		}
	}
	if len(failures) > 0 {
		return exitPartial
	}
	return exitOK
}

// hasFatalFailure reports whether the named collector already failed in a way
// that dooms further requests (bad credentials), per fatal.
func hasFatalFailure(failures []collector.Failure, name string, fatal func(error) bool) bool {
	for _, f := range failures {
		if f.Collector == name && fatal(f.Err) {
			return true
		}
	}
	return false
}

func signozFatal(err error) bool {
	return errors.Is(err, signoz.ErrUnauthorized) || errors.Is(err, signoz.ErrForbidden)
}

// changeSourceFailed reports whether a source of change events (GitHub, the
// changes file) failed, so the verdict does not claim "no changes" when it
// could not read them. Observability backends and status pages are not
// change sources.
func changeSourceFailed(failures []collector.Failure) bool {
	for _, f := range failures {
		switch f.Collector {
		case signoz.Source, prometheus.Source, loki.Source, statuspage.Source, expiry.Source, probe.Source:
		default:
			return true
		}
	}
	return false
}

// sourceFailed reports whether the named collector failed.
func sourceFailed(failures []collector.Failure, name string) bool {
	for _, f := range failures {
		if f.Collector == name {
			return true
		}
	}
	return false
}

// warningReporter is implemented by collectors that record non-fatal warnings
// (for example, an untested SigNoz server version or a query warning).
type warningReporter interface {
	Warnings() []string
}

// githubAPI is the GitHub REST API root. Tests point it at a local server.
var githubAPI = github.DefaultBaseURL

// httpRequestTimeout bounds each individual API request; --timeout bounds the run.
const httpRequestTimeout = 30 * time.Second

// builtSources are the configured collectors, plus the observability backends
// the analysis reads from directly.
type builtSources struct {
	collectors []collector.Collector
	signoz     *signoz.Collector     // nil when not configured
	prometheus *prometheus.Collector // nil when not configured
	loki       *loki.Collector       // nil when not configured; never with signoz
	expiry     *expiry.Collector     // nil when nothing is listed
	probe      *probe.Collector      // nil when no probes are listed
	now        time.Time
}

// buildCollectors creates a collector for each configured source. Secrets are
// read with lookupEnv (normally os.LookupEnv); now is when the run started.
func buildCollectors(cfg *config.Config, lookupEnv func(string) (string, bool), now time.Time) (builtSources, error) {
	b := builtSources{now: now}
	if e := cfg.Expiry; e != nil && len(e.Certificates)+len(e.Domains)+len(e.Credentials) > 0 {
		creds := make([]expiry.Credential, len(e.Credentials))
		for i, cr := range e.Credentials {
			creds[i] = expiry.Credential{Name: cr.Name, Expires: cr.ExpiresAt}
		}
		b.expiry = expiry.New(expiry.Options{Certificates: e.Certificates, Domains: e.Domains, Credentials: creds},
			func() time.Time { return now })
		b.collectors = append(b.collectors, b.expiry)
	}
	if p := cfg.ChangesFilePath(); p != "" {
		b.collectors = append(b.collectors, changesfile.New(p, cfg.Location()))
	}
	if sz := cfg.Sources.SigNoz; sz != nil {
		c, err := newSigNozCollector(sz, lookupEnv)
		if err != nil {
			return builtSources{}, err
		}
		b.collectors = append(b.collectors, c)
		b.signoz = c
	}
	if p := cfg.Sources.Prometheus; p != nil {
		c, err := newPrometheusCollector(p, lookupEnv, now)
		if err != nil {
			return builtSources{}, err
		}
		b.collectors = append(b.collectors, c)
		b.prometheus = c
	}
	if l := cfg.Sources.Loki; l != nil {
		c, err := newLokiCollector(l, lookupEnv)
		if err != nil {
			return builtSources{}, err
		}
		b.collectors = append(b.collectors, c)
		b.loki = c
	}
	if gh := cfg.Sources.GitHub; gh != nil {
		c, err := newGitHubCollector(gh, cfg.ServiceFor, lookupEnv)
		if err != nil {
			return builtSources{}, err
		}
		b.collectors = append(b.collectors, c)
	}
	if len(cfg.Sources.StatusPages) > 0 {
		pages := make([]statuspage.Page, len(cfg.Sources.StatusPages))
		for i, p := range cfg.Sources.StatusPages {
			pages[i] = statuspage.Page{Provider: p.Provider, URL: p.URL, Hosts: p.Hosts, Components: p.Components}
		}
		c, err := statuspage.New(pages, &http.Client{Timeout: httpRequestTimeout})
		if err != nil {
			return builtSources{}, fmt.Errorf("sources.status_pages: %w", err)
		}
		b.collectors = append(b.collectors, c)
	}
	if p := cfg.Probes; p != nil {
		b.probe = newProbeCollector(p, b.prometheus, now)
		b.collectors = append(b.collectors, b.probe)
	}
	if len(b.collectors) == 0 {
		return builtSources{}, errors.New("no collectors configured for the enabled sources")
	}
	return b, nil
}

// analysisSources picks a backend per capability (ADR-0012): traffic from
// Prometheus when configured, otherwise SigNoz; error samples from SigNoz or
// Loki, of which only one can be configured (ADR-0024). A backend whose
// collector already failed fatally (bad credentials) is left out, so the
// analysis does not repeat doomed requests; its failure is already reported.
func (b builtSources) analysisSources(failures []collector.Failure) analysisSources {
	src := analysisSources{Now: b.now}
	// Set only when configured: a nil pointer in an interface is not a nil
	// interface, and the analysis tests for nil.
	if b.expiry != nil {
		src.Expiry = b.expiry
	}
	if b.probe != nil {
		src.Probes = b.probe
	}
	if b.signoz != nil && !hasFatalFailure(failures, signoz.Source, signozFatal) {
		src.Errors = b.signoz.Client()
		src.Traffic = b.signoz.Client()
	}
	if b.loki != nil && !hasFatalFailure(failures, loki.Source, loki.IsFatal) {
		src.Errors = b.loki.Client()
	}
	if b.prometheus != nil && !hasFatalFailure(failures, prometheus.Source, prometheus.IsFatal) {
		src.Traffic = b.prometheus.Client()
	}
	return src
}

// newPrometheusCollector reads the credentials from the environment variables
// named in the config; a named but missing variable is an error.
func newPrometheusCollector(p *config.Prometheus, lookupEnv func(string) (string, bool), now time.Time) (*prometheus.Collector, error) {
	opts := prometheus.Options{
		URL:          p.URL,
		ServiceLabel: p.ServiceLabel,
		Requests:     p.Requests,
		Errors:       p.Errors,
		Now:          func() time.Time { return now },
	}
	var err error
	if opts.BearerToken, opts.BasicUser, opts.BasicPassword, err = credentials("sources.prometheus", p.BearerTokenEnv, p.BasicAuth, lookupEnv); err != nil {
		return nil, err
	}
	return prometheus.New(opts, p.AlertsEnabled(), &http.Client{Timeout: httpRequestTimeout})
}

// newLokiCollector reads the credentials from the environment variables named
// in the config; a named but missing variable is an error.
func newLokiCollector(l *config.Loki, lookupEnv func(string) (string, bool)) (*loki.Collector, error) {
	opts := loki.Options{
		URL:          l.URL,
		Tenant:       l.Tenant,
		ServiceLabel: l.ServiceLabel,
		Query:        l.Query,
		PeerField:    l.PeerField,
	}
	var err error
	if opts.BearerToken, opts.BasicUser, opts.BasicPassword, err = credentials("sources.loki", l.BearerTokenEnv, l.BasicAuth, lookupEnv); err != nil {
		return nil, err
	}
	return loki.New(opts, &http.Client{Timeout: httpRequestTimeout})
}

// credentials reads the secrets the config block called name refers to. The
// config allows a bearer token or basic auth, not both.
func credentials(name, bearerTokenEnv string, basic *config.BasicAuth, lookupEnv func(string) (string, bool)) (token, user, password string, err error) {
	if bearerTokenEnv != "" {
		if token, err = config.Secret(bearerTokenEnv, lookupEnv); err != nil {
			return "", "", "", fmt.Errorf("%s: %w; it must hold a read-only token", name, err)
		}
	}
	if basic != nil {
		user = basic.Username
		if password, err = config.Secret(basic.PasswordEnv, lookupEnv); err != nil {
			return "", "", "", fmt.Errorf("%s.basic_auth: %w", name, err)
		}
	}
	return token, user, password, nil
}

// newProbeCollector reads probe history through the Prometheus source, when
// there is one (ADR-0015); without it only live probes run. now is when the
// run started.
func newProbeCollector(p *config.Probes, prom *prometheus.Collector, now time.Time) *probe.Collector {
	opts := probe.Options{Label: p.ProbeLabel, Range: p.Range}
	for _, t := range p.Targets {
		opts.Targets = append(opts.Targets, probe.Target{
			Provider: t.Provider, Target: t.Target, Hosts: t.Hosts, Live: t.Live, LiveURL: t.LiveURL,
		})
	}
	if prom != nil {
		opts.History = prom.Client()
	}
	return probe.New(opts, func() time.Time { return now })
}

// newSigNozCollector reads the API key from the environment variable named in
// the config. When api_key_env is set, a missing or empty variable is an error
// so a typo never silently sends unauthenticated requests.
func newSigNozCollector(sz *config.SigNoz, lookupEnv func(string) (string, bool)) (*signoz.Collector, error) {
	var apiKey string
	if sz.APIKeyEnv != "" {
		k, err := config.Secret(sz.APIKeyEnv, lookupEnv)
		if err != nil {
			return nil, fmt.Errorf("sources.signoz: %w; it must hold a read-only SigNoz API key", err)
		}
		apiKey = k
	}
	return signoz.New(sz.URL, apiKey, &http.Client{Timeout: httpRequestTimeout})
}

// newGitHubCollector reads the token from the environment variable named in
// the config. A variable that is named but missing or empty is an error, so a
// typo never silently falls back to anonymous, rate-limited access.
func newGitHubCollector(gh *config.GitHub, serviceFor func(string) string, lookupEnv func(string) (string, bool)) (*github.Collector, error) {
	var token string
	if gh.TokenEnv != "" {
		t, err := config.Secret(gh.TokenEnv, lookupEnv)
		if err != nil {
			return nil, fmt.Errorf("sources.github: %w; it must hold a read-only GitHub token", err)
		}
		token = t
	}
	c, err := github.New(gh.Repos, token, githubAPI, &http.Client{Timeout: httpRequestTimeout}, serviceFor)
	if err != nil {
		return nil, err
	}
	c.SetLive(github.Live{Environments: gh.Environments, Branches: gh.Branches})
	return c, nil
}
