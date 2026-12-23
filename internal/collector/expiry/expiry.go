// Package expiry checks certificates, domain registrations and credentials
// the user listed for expiry (ADR-0014).
//
// A check describes now, not the incident window: a certificate that expired
// last night and was renewed this morning looks healthy today. So each
// Finding records when it was checked, and the analysis only uses findings
// that fall in the window or are still expired in a window that reaches now.
//
// Nothing is discovered: only listed hosts, domains and credentials are
// checked. Certificates are read with a TLS handshake that does not verify
// (an expired certificate must still be read) and sends no request. Domains
// are looked up over RDAP (https://rdap.org/domain/<name>, which redirects to
// the registry), so the domain name is sent to that public service.
package expiry

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
)

const (
	// Source is the value of Event.Source for expiry findings.
	Source = "expiry"

	// DefaultRDAP is the bootstrap RDAP service; it redirects to the registry.
	DefaultRDAP = "https://rdap.org"

	userAgent = "wasitus"
	maxBody   = 1 << 20
)

// Kind is what was checked.
type Kind string

const (
	KindCertificate Kind = "certificate"
	KindDomain      Kind = "domain"
	KindCredential  Kind = "credential"
)

// Credential is an expiry date the user wrote down. The secret itself is
// never in the config.
type Credential struct {
	Name    string
	Expires time.Time
}

// Options list what to check.
type Options struct {
	Certificates []string // host or host:port; port 443 when omitted
	Domains      []string
	Credentials  []Credential
	RDAPBase     string // DefaultRDAP when empty; tests point it elsewhere
	Timeout      time.Duration
}

// Finding is one checked item.
type Finding struct {
	Kind      Kind
	Subject   string    // host:port, domain or credential name
	Expires   time.Time // NotAfter, registration expiry, or the written date
	Issued    time.Time // certificates only: NotBefore
	CheckedAt time.Time
}

// ExpiredAt reports whether the item was expired at t.
func (f Finding) ExpiredAt(t time.Time) bool { return !f.Expires.After(t) }

// Collector runs the checks and turns findings into timeline events.
type Collector struct {
	opts Options
	now  func() time.Time
	http *http.Client
	dial func(ctx context.Context, network, addr string) (net.Conn, error)

	mu       sync.Mutex
	findings []Finding
}

// New returns a collector. now is the clock (time.Now outside tests).
func New(opts Options, now func() time.Time) *Collector {
	if opts.RDAPBase == "" {
		opts.RDAPBase = DefaultRDAP
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	d := &net.Dialer{Timeout: opts.Timeout}
	return &Collector{opts: opts, now: now, http: &http.Client{Timeout: opts.Timeout}, dial: d.DialContext}
}

// Name implements collector.Collector.
func (c *Collector) Name() string { return Source }

// Findings returns what the last Collect call found, in a stable order.
func (c *Collector) Findings() []Finding {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.findings)
}

// Collect implements collector.Collector. It returns events for findings
// relevant to w: an expiry inside w, or a certificate issued inside w (it
// replaced an earlier one). A check that fails is an error for that item;
// the others still run.
func (c *Collector) Collect(ctx context.Context, w event.Window) ([]event.Event, error) {
	now := c.now().UTC()
	type result struct {
		f   Finding
		err error
	}
	var jobs []func() result
	for _, h := range c.opts.Certificates {
		jobs = append(jobs, func() result { f, err := c.certificate(ctx, h, now); return result{f, err} })
	}
	for _, d := range c.opts.Domains {
		jobs = append(jobs, func() result { f, err := c.domain(ctx, d, now); return result{f, err} })
	}
	results := make([]result, len(jobs))
	var wg sync.WaitGroup
	for i, job := range jobs {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = job() }()
	}
	wg.Wait()

	var findings []Finding
	var errs []error
	for _, r := range results {
		if r.err != nil {
			errs = append(errs, r.err)
			continue
		}
		findings = append(findings, r.f)
	}
	for _, cr := range c.opts.Credentials {
		findings = append(findings, Finding{Kind: KindCredential, Subject: cr.Name, Expires: cr.Expires.UTC(), CheckedAt: now})
	}
	slices.SortFunc(findings, func(a, b Finding) int {
		return strings.Compare(string(a.Kind)+a.Subject, string(b.Kind)+b.Subject)
	})
	c.mu.Lock()
	c.findings = findings
	c.mu.Unlock()

	var events []event.Event
	for _, f := range findings {
		events = append(events, f.events(w)...)
	}
	return events, errors.Join(errs...)
}

// events are the timeline entries for f within w.
func (f Finding) events(w event.Window) []event.Event {
	var out []event.Event
	if w.Contains(f.Expires) {
		out = append(out, event.Event{
			ID:       fmt.Sprintf("expiry:%s:%s:expired", f.Kind, f.Subject),
			Time:     f.Expires,
			Kind:     event.KindExternal,
			Source:   Source,
			Title:    fmt.Sprintf("%s %s expired", f.Kind, f.Subject),
			Severity: event.SeverityCritical,
			Attrs:    map[string]string{"kind": string(f.Kind), "subject": f.Subject},
		})
	}
	if f.Kind == KindCertificate && w.Contains(f.Issued) {
		out = append(out, event.Event{
			ID:       fmt.Sprintf("expiry:%s:%s:issued", f.Kind, f.Subject),
			Time:     f.Issued,
			Kind:     event.KindExternal,
			Source:   Source,
			Title:    fmt.Sprintf("%s now serves a certificate issued at this time (it replaced an earlier one)", f.Subject),
			Severity: event.SeverityInfo,
			Attrs:    map[string]string{"kind": string(f.Kind), "subject": f.Subject},
		})
	}
	return out
}

// certificate reads the leaf certificate host serves, without verifying it.
func (c *Collector) certificate(ctx context.Context, hostPort string, now time.Time) (Finding, error) {
	hostPort = strings.TrimSpace(hostPort)
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		host, port = hostPort, "443"
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1] // JoinHostPort adds an IPv6 address's brackets
		}
	}
	addr := net.JoinHostPort(host, port)
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	raw, err := c.dial(ctx, "tcp", addr)
	if err != nil {
		return Finding{}, fmt.Errorf("certificate %s: %w", addr, err)
	}
	defer raw.Close()
	conn := tls.Client(raw, &tls.Config{
		ServerName: host,
		// An expired or otherwise invalid certificate must still be read:
		// reading it is the point. Nothing is sent after the handshake.
		InsecureSkipVerify: true, //nolint:gosec // see above
	})
	if err := conn.HandshakeContext(ctx); err != nil {
		return Finding{}, fmt.Errorf("certificate %s: handshake: %w", addr, err)
	}
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return Finding{}, fmt.Errorf("certificate %s: no certificate served", addr)
	}
	leaf := certs[0]
	return Finding{Kind: KindCertificate, Subject: addr, Expires: leaf.NotAfter.UTC(), Issued: leaf.NotBefore.UTC(), CheckedAt: now}, nil
}

type rdapDomain struct {
	Events []struct {
		Action string    `json:"eventAction"`
		Date   time.Time `json:"eventDate"`
	} `json:"events"`
}

// domain reads the registration's expiry date over RDAP.
func (c *Collector) domain(ctx context.Context, name string, now time.Time) (Finding, error) {
	name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	u, err := url.Parse(strings.TrimRight(c.opts.RDAPBase, "/"))
	if err != nil {
		return Finding{}, fmt.Errorf("domain %s: RDAP base: %w", name, err)
	}
	u = u.JoinPath("domain", name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Finding{}, fmt.Errorf("domain %s: %w", name, err)
	}
	req.Header.Set("Accept", "application/rdap+json, application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return Finding{}, fmt.Errorf("domain %s: RDAP: %w", name, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return Finding{}, fmt.Errorf("domain %s: read RDAP answer: %w", name, err)
	}
	if resp.StatusCode != http.StatusOK {
		return Finding{}, fmt.Errorf("domain %s: RDAP answered HTTP %d", name, resp.StatusCode)
	}
	expires, err := parseRDAP(body)
	if err != nil {
		return Finding{}, fmt.Errorf("domain %s: %w", name, err)
	}
	return Finding{Kind: KindDomain, Subject: name, Expires: expires, CheckedAt: now}, nil
}

// parseRDAP returns the expiration date in an RDAP domain answer.
func parseRDAP(body []byte) (time.Time, error) {
	var d rdapDomain
	if err := json.Unmarshal(body, &d); err != nil {
		return time.Time{}, fmt.Errorf("decode RDAP answer: %w", err)
	}
	for _, e := range d.Events {
		if e.Action == "expiration" && !e.Date.IsZero() {
			return e.Date.UTC(), nil
		}
	}
	return time.Time{}, errors.New("the RDAP answer has no expiration date")
}
