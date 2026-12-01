// Package statuspage reads provider incidents from Atlassian Statuspage pages
// (GET <page>/api/v2/incidents.json, public and unauthenticated) and turns
// them into external timeline events (ADR-0013).
//
// Statuspage returns the last 50 incidents. When the oldest one returned is
// newer than the window, older incidents may be missing, and the collector
// warns. A page that cannot be read is an error for that page; the others
// are still returned.
package statuspage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/redact"
)

const (
	// Source is the value of Event.Source for incidents from status pages.
	Source = "statuspage"

	// Attribute keys on incident events, read by the analysis.
	AttrProvider   = "provider"
	AttrIncident   = "incident" // the incident's own name
	AttrImpact     = "impact"
	AttrStatus     = "status"
	AttrHosts      = "provider_hosts" // comma-separated, lower case
	AttrComponents = "components"     // comma-separated, as the page names them
	// AttrRelevant is "true" when the incident may be used as evidence:
	// impact above none and, if the page lists components, touching one.
	AttrRelevant = "relevant"

	userAgent = "wasitus"
	maxBody   = 4 << 20 // 4 MiB; 50 incidents with updates are well under 1
)

// Page is one provider's status page.
type Page struct {
	Provider   string   // name used in titles and evidence
	URL        string   // the page, such as https://status.example.com
	Hosts      []string // hosts that are this provider, to match failing calls
	Components []string // only incidents touching these count as evidence; empty = all
}

// Collector reads every configured page.
type Collector struct {
	pages []Page
	http  *http.Client

	mu       sync.Mutex
	warnings []string
}

// New validates the pages. httpClient nil uses http.DefaultClient.
func New(pages []Page, httpClient *http.Client) (*Collector, error) {
	for _, p := range pages {
		u, err := url.Parse(p.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return nil, fmt.Errorf("statuspage %q: URL %q must be an http or https URL without user info", p.Provider, p.URL)
		}
		if strings.TrimSpace(p.Provider) == "" {
			return nil, fmt.Errorf("statuspage %q: provider name is required", p.URL)
		}
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Collector{pages: pages, http: httpClient}, nil
}

// Name implements collector.Collector.
func (c *Collector) Name() string { return Source }

// EventsAreSpans marks incidents as spans (collector.SpanCollector): one that
// began before the window and is still open, or resolved inside it, overlaps
// the window and stays on the timeline.
func (c *Collector) EventsAreSpans() {}

// Warnings returns non-fatal notes from the last Collect call.
func (c *Collector) Warnings() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.warnings)
}

// Collect implements collector.Collector: one GET per page, concurrently.
func (c *Collector) Collect(ctx context.Context, w event.Window) ([]event.Event, error) {
	type result struct {
		events []event.Event
		warn   string
		err    error
	}
	results := make([]result, len(c.pages))
	var wg sync.WaitGroup
	for i, p := range c.pages {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ev, warn, err := c.page(ctx, p, w)
			results[i] = result{ev, warn, err}
		}()
	}
	wg.Wait()

	var events []event.Event
	var warns []string
	var errs []error
	for i, r := range results {
		events = append(events, r.events...)
		if r.warn != "" {
			warns = append(warns, r.warn)
		}
		if r.err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.pages[i].Provider, r.err))
		}
	}
	c.mu.Lock()
	c.warnings = warns
	c.mu.Unlock()
	return events, errors.Join(errs...)
}

type incidentsResponse struct {
	Incidents []incident `json:"incidents"`
}

type incident struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Impact     string     `json:"impact"`
	CreatedAt  *time.Time `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	// ScheduledFor is set on scheduled maintenance: when the work starts.
	ScheduledFor *time.Time `json:"scheduled_for"`
	Shortlink    string     `json:"shortlink"`
	Components   []struct {
		Name string `json:"name"`
	} `json:"components"`
}

func (c *Collector) page(ctx context.Context, p Page, w event.Window) ([]event.Event, string, error) {
	u, _ := url.Parse(strings.TrimRight(p.URL, "/"))
	if u.Path == "" {
		u.Path = "/"
	}
	u = u.JoinPath("api", "v2", "incidents.json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("GET %s: %w", u.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, "", fmt.Errorf("read response: %w", err)
	}
	if len(body) > maxBody {
		return nil, "", fmt.Errorf("response is larger than %d bytes", maxBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, "", fmt.Errorf("GET %s: HTTP %d", u.Path, resp.StatusCode)
	}
	events, oldest, total, err := decode(body, p, w)
	if err != nil {
		return nil, "", err
	}
	// A full page whose oldest incident is inside the window may have
	// dropped older ones that overlap it.
	var warn string
	if total >= pageSize && oldest.After(w.From) {
		warn = fmt.Sprintf("%s: the status page lists only incidents since %s; older ones in the window may be missing",
			p.Provider, oldest.UTC().Format(time.RFC3339))
	}
	return events, warn, nil
}

// pageSize is how many incidents Statuspage returns at most.
const pageSize = 50

// decode turns a page's incidents into events, keeping those that overlap w.
// oldest is the earliest incident start seen and total how many incidents the
// page returned, to detect truncated history.
func decode(body []byte, p Page, w event.Window) (events []event.Event, oldest time.Time, total int, err error) {
	var r incidentsResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, time.Time{}, 0, fmt.Errorf("decode incidents: %w", err)
	}
	total = len(r.Incidents)
	provider := clean(p.Provider)
	hosts := make([]string, 0, len(p.Hosts))
	for _, h := range p.Hosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			hosts = append(hosts, h)
		}
	}
	for _, in := range r.Incidents {
		start := in.StartedAt
		if start == nil || start.IsZero() {
			start = in.CreatedAt
		}
		if start == nil || start.IsZero() {
			continue
		}
		s := start.UTC()
		if oldest.IsZero() || s.Before(oldest) {
			oldest = s
		}
		// Scheduled maintenance: not started yet is no incident, and once
		// started without a real started_at it runs from scheduled_for, not
		// from when it was announced (often days before; with no resolved_at
		// it would look open since). A real started_at wins: work begun early
		// began then.
		if strings.EqualFold(clean(in.Status), "scheduled") {
			continue
		}
		realStart := in.StartedAt != nil && !in.StartedAt.IsZero() &&
			(in.CreatedAt == nil || !in.StartedAt.Equal(*in.CreatedAt))
		if !realStart && in.ScheduledFor != nil && !in.ScheduledFor.IsZero() && in.ScheduledFor.After(s) {
			s = in.ScheduledFor.UTC()
		}
		var end *time.Time
		if in.ResolvedAt != nil && !in.ResolvedAt.IsZero() {
			// A resolved_at before the start (times edited by hand) still
			// means resolved: closed at its start, not open for ever.
			e := in.ResolvedAt.UTC()
			if e.Before(s) {
				e = s
			}
			end = &e
		}
		// Overlap with the window: starts before it ends, and is unresolved
		// or resolved after it starts.
		if s.After(w.To) || (end != nil && end.Before(w.From)) {
			continue
		}
		impact := strings.ToLower(clean(in.Impact))
		var comps []string
		for _, c := range in.Components {
			if n := clean(c.Name); n != "" {
				comps = append(comps, n)
			}
		}
		name := clean(in.Name)
		if name == "" {
			name = "unnamed incident"
		}
		ev := event.Event{
			ID:       fmt.Sprintf("statuspage:%s:%s", strings.ToLower(provider), clean(in.ID)),
			Time:     s,
			End:      end,
			Kind:     event.KindExternal,
			Source:   Source,
			Title:    redact.Truncate(fmt.Sprintf("%s status: %s (%s)", provider, name, orUnknown(impact)), 200),
			Severity: severity(impact),
			Link:     safeLink(in.Shortlink),
			Attrs: map[string]string{
				AttrProvider:   provider,
				AttrIncident:   redact.Truncate(name, 160),
				AttrImpact:     impact,
				AttrStatus:     strings.ToLower(clean(in.Status)),
				AttrHosts:      strings.Join(hosts, ","),
				AttrComponents: strings.Join(comps, ","),
				AttrRelevant:   fmt.Sprint(relevant(impact, comps, p.Components)),
			},
		}
		if in.ID == "" {
			ev.ID = fmt.Sprintf("statuspage:%s:%d", strings.ToLower(provider), s.UnixMilli())
		}
		events = append(events, ev)
	}
	return events, oldest, total, nil
}

// relevant reports whether an incident may be used as evidence: impact above
// none, and touching a configured component when the page lists any.
func relevant(impact string, comps, want []string) bool {
	if impact == "" || impact == "none" {
		return false
	}
	if len(want) == 0 {
		return true
	}
	for _, c := range comps {
		for _, w := range want {
			if strings.EqualFold(strings.TrimSpace(w), c) {
				return true
			}
		}
	}
	return false
}

func severity(impact string) event.Severity {
	switch impact {
	case "critical", "major":
		return event.SeverityCritical
	case "minor":
		return event.SeverityWarning
	default:
		return event.SeverityInfo
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown impact"
	}
	return s
}

// safeLink keeps an http(s) link without user info, else nothing.
func safeLink(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	u.User = nil
	return clean(u.String())
}

func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
