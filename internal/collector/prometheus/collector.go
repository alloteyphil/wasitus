package prometheus

import (
	"context"
	"net/http"
	"slices"
	"sync"

	"github.com/alloteyphil/wasitus/internal/event"
)

// Collector implements collector.Collector for Prometheus: it puts alert
// history on the timeline. Traffic for the analysis comes from Client.
type Collector struct {
	client *Client
	alerts bool

	mu       sync.Mutex
	warnings []string
}

// New returns a collector. alerts false leaves the timeline without
// Prometheus alerts (traffic is still available from Client).
func New(opts Options, alerts bool, httpClient *http.Client) (*Collector, error) {
	c, err := NewClient(opts, httpClient)
	if err != nil {
		return nil, err
	}
	return &Collector{client: c, alerts: alerts}, nil
}

// Name implements collector.Collector.
func (c *Collector) Name() string { return Source }

// Client returns the API client, which also serves traffic to the analysis.
func (c *Collector) Client() *Client { return c.client }

// Warnings returns the non-fatal warnings from the last Collect call.
func (c *Collector) Warnings() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.warnings)
}

// Collect implements collector.Collector.
func (c *Collector) Collect(ctx context.Context, w event.Window) ([]event.Event, error) {
	if !c.alerts {
		return nil, nil
	}
	events, warns, err := c.client.Alerts(ctx, w)
	c.mu.Lock()
	c.warnings = slices.Compact(slices.Clone(warns))
	c.mu.Unlock()
	return events, err
}
