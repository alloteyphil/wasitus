package prometheus

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

// TrafficBuckets returns request and error counts per service for the
// step-wide buckets that start in [w.From, w.To). w should start and end on
// step boundaries. It implements collector.TrafficSource; see the package
// comment for how points become buckets.
func (c *Client) TrafficBuckets(ctx context.Context, w event.Window, step time.Duration) (map[string][]collector.TrafficBucket, []string, error) {
	if step <= 0 {
		return nil, nil, fmt.Errorf("step must be positive, got %s", step)
	}
	// The point at t is the bucket starting at t-step, so evaluate from the
	// end of the first bucket to the end of the last.
	start, end := w.From.Add(step), w.To
	width := formatDuration(step)

	reqSeries, warns, err := c.queryRange(ctx, strings.ReplaceAll(c.requests, BucketPlaceholder, width), start, end, step)
	if err != nil {
		return nil, warns, fmt.Errorf("requests query: %w", err)
	}
	errSeries, w2, err := c.queryRange(ctx, strings.ReplaceAll(c.errors, BucketPlaceholder, width), start, end, step)
	warns = append(warns, w2...)
	if err != nil {
		return nil, warns, fmt.Errorf("errors query: %w", err)
	}

	requests, w3 := c.sumByService("requests", reqSeries, step)
	errs, w4 := c.sumByService("errors", errSeries, step)
	warns = append(warns, w3...)
	warns = append(warns, w4...)

	out := make(map[string][]collector.TrafficBucket, len(requests))
	for svc, byStart := range requests {
		starts := slices.SortedFunc(maps.Keys(byStart), func(a, b time.Time) int { return a.Compare(b) })
		buckets := make([]collector.TrafficBucket, 0, len(starts))
		for _, s := range starts {
			buckets = append(buckets, collector.TrafficBucket{
				Start:    s,
				Requests: toCount(byStart[s]),
				Errors:   toCount(errs[svc][s]), // no point: no 5xx in that bucket
			})
		}
		out[svc] = buckets
	}
	return out, warns, nil
}

// sumByService adds up the series of each service, keyed by bucket start.
func (c *Client) sumByService(name string, ss []series, step time.Duration) (map[string]map[time.Time]float64, []string) {
	out := make(map[string]map[time.Time]float64)
	unlabelled := 0
	for _, s := range ss {
		svc := clean(s.labels[c.opts.ServiceLabel])
		if svc == "" {
			unlabelled++
			continue
		}
		if out[svc] == nil {
			out[svc] = make(map[time.Time]float64)
		}
		for _, p := range s.points {
			out[svc][p.t.Add(-step)] += p.v
		}
	}
	var warns []string
	if unlabelled > 0 {
		warns = append(warns, fmt.Sprintf("the %s query returned %d series without a %q label; they were skipped (group the query by %s)",
			name, unlabelled, c.opts.ServiceLabel, c.opts.ServiceLabel))
	}
	return out, warns
}

// toCount rounds an increase() result to whole requests; negative values
// (which a buggy exporter can produce) count as zero.
func toCount(v float64) int {
	if v <= 0 {
		return 0
	}
	if v >= math.MaxInt32 {
		return math.MaxInt32
	}
	return int(math.Round(v))
}
