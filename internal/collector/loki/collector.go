package loki

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/redact"
)

// criticalCount is how many error logs make a service's symptom critical, the
// same as for SigNoz's error spans.
const criticalCount = 5

// Collector implements collector.Collector for Loki: it puts each service's
// error logs on the timeline as one symptom. The samples for the analysis come
// from Client.
type Collector struct {
	client *Client

	mu       sync.Mutex
	warnings []string
}

// New returns a collector. See NewClient for the parameters.
func New(opts Options, httpClient *http.Client) (*Collector, error) {
	c, err := NewClient(opts, httpClient)
	if err != nil {
		return nil, err
	}
	return &Collector{client: c}, nil
}

// Name implements collector.Collector.
func (c *Collector) Name() string { return Source }

// Client returns the API client, which also serves error samples to the
// analysis.
func (c *Collector) Client() *Client { return c.client }

// Warnings returns the non-fatal warnings from the last Collect call.
func (c *Collector) Warnings() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.warnings)
}

// Collect implements collector.Collector.
func (c *Collector) Collect(ctx context.Context, w event.Window) ([]event.Event, error) {
	samples, warns, err := c.client.ErrorSamples(ctx, w)
	c.mu.Lock()
	c.warnings = warns
	c.mu.Unlock()
	// Truncation is already in the warnings; the timeline is still right.
	if errors.Is(err, collector.ErrTruncated) {
		err = nil
	}
	return symptoms(samples), err
}

// symptoms returns one event per service that logged errors, from its first
// error to its last. samples are in time order.
func symptoms(samples []collector.ErrorSample) []event.Event {
	byService := map[string][]collector.ErrorSample{}
	for _, s := range samples {
		byService[s.Service] = append(byService[s.Service], s)
	}
	var events []event.Event
	for _, svc := range slices.Sorted(maps.Keys(byService)) {
		group := byService[svc]
		from, to := group[0].Time, group[len(group)-1].Time
		e := event.Event{
			ID:       fmt.Sprintf("%s:errors:%s:%d", Source, svc, from.UnixMilli()),
			Time:     from,
			Kind:     event.KindSymptom,
			Source:   Source,
			Service:  svc,
			Title:    title(group),
			Severity: event.SeverityWarning,
			Attrs:    map[string]string{"signal": "logs", "error_count": strconv.Itoa(len(group))},
		}
		if to.After(from) {
			e.End = &to
		}
		if len(group) >= criticalCount {
			e.Severity = event.SeverityCritical
		}
		if t := group[0].ExceptionType; t != "" {
			e.Attrs["exception_type"] = t
		}
		events = append(events, e)
	}
	return events
}

func title(group []collector.ErrorSample) string {
	noun := "error logs"
	if len(group) == 1 {
		noun = "error log"
	}
	// Cut at a word boundary, so the redactor that runs at render time still
	// recognises what is left.
	if detail := redact.Truncate(group[0].Message, 100); detail != "" {
		return fmt.Sprintf("%d %s (%s)", len(group), noun, detail)
	}
	return fmt.Sprintf("%d %s", len(group), noun)
}
