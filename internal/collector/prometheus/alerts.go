package prometheus

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
)

const (
	// AlertStep is the resolution of alert history.
	AlertStep = time.Minute

	alertsQuery = `ALERTS{alertstate="firing"}`
)

// Alerts returns FIRED and RESOLVED events for alerts active in w, read from
// the ALERTS series (see the package comment).
func (c *Client) Alerts(ctx context.Context, w event.Window) ([]event.Event, []string, error) {
	// Start one step before the window: a run that already has a point there
	// was firing before the window, so its start is unknown.
	first := w.From.Truncate(AlertStep).Add(-AlertStep)
	last := w.To.Truncate(AlertStep)
	if c.opts.Now != nil {
		if now := c.opts.Now().Truncate(AlertStep); now.Before(last) {
			last = now
		}
	}
	if last.Before(first) {
		return nil, nil, nil // the window has not begun
	}
	ss, warns, err := c.queryRange(ctx, alertsQuery, first, last, AlertStep)
	if err != nil {
		return nil, warns, fmt.Errorf("alerts query: %w", err)
	}

	var events []event.Event
	for _, s := range ss {
		events = append(events, c.alertEvents(s, first, last, w)...)
	}
	slices.SortFunc(events, func(a, b event.Event) int {
		return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.ID, b.ID))
	})
	return events, warns, nil
}

// alertEvents turns one ALERTS series into events. Points are evaluation
// times when the alert was firing; a gap longer than a step ends a run.
func (c *Client) alertEvents(s series, first, last time.Time, w event.Window) []event.Event {
	if len(s.points) == 0 {
		return nil
	}
	pts := slices.Clone(s.points)
	slices.SortFunc(pts, func(a, b point) int { return a.t.Compare(b.t) })

	name := clean(s.labels["alertname"])
	if name == "" {
		name = "unnamed alert"
	}
	fp := labelHash(s.labels)
	service := clean(s.labels[c.opts.ServiceLabel])
	severity := alertSeverity(s.labels["severity"])

	var out []event.Event
	runStart := pts[0].t
	for i := range pts {
		end := i == len(pts)-1 || pts[i+1].t.Sub(pts[i].t) > AlertStep
		if !end {
			continue
		}
		runEnd := pts[i].t
		firing := -1 // index in out of this run's FIRED event
		// A run that starts at the first evaluation began before the window.
		if runStart.After(first) && w.Contains(runStart) {
			out = append(out, event.Event{
				ID:       alertID(fp, runStart, "firing"),
				Time:     runStart,
				Kind:     event.KindSymptom,
				Source:   Source,
				Service:  service,
				Title:    "Alert FIRED: " + name,
				Severity: severity,
				Attrs:    alertAttrs(name, "firing", fp),
			})
			firing = len(out) - 1
		}
		// A run that reaches the last evaluation is still firing.
		if resolved := runEnd.Add(AlertStep); runEnd.Before(last) && w.Contains(resolved) {
			if firing >= 0 {
				out[firing].End = &resolved
			}
			out = append(out, event.Event{
				ID:       alertID(fp, resolved, "resolved"),
				Time:     resolved,
				Kind:     event.KindSymptom,
				Source:   Source,
				Service:  service,
				Title:    "Alert RESOLVED: " + name,
				Severity: event.SeverityInfo,
				Attrs:    alertAttrs(name, "resolved", fp),
			})
		}
		if i+1 < len(pts) {
			runStart = pts[i+1].t
		}
	}
	return out
}

// labelHash identifies one alert instance by its labels, leaving out the
// series name and the state.
func labelHash(labels map[string]string) uint64 {
	h := fnv.New64a()
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if k == "__name__" || k == "alertstate" {
			continue
		}
		fmt.Fprintf(h, "%s\x00%s\x00", k, labels[k])
	}
	return h.Sum64()
}

func alertID(fp uint64, t time.Time, state string) string {
	return fmt.Sprintf("prometheus:alert:%x:%d:%s", fp, t.UnixMilli(), state)
}

func alertAttrs(name, state string, fp uint64) map[string]string {
	return map[string]string{
		"rule_name":   name,
		"state":       state,
		"fingerprint": strconv.FormatUint(fp, 16),
	}
}

func alertSeverity(s string) event.Severity {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical", "fatal", "error", "page", "p1", "sev1":
		return event.SeverityCritical
	case "info", "low", "none":
		return event.SeverityInfo
	default:
		return event.SeverityWarning
	}
}
