package prometheus

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// ProbeStep is the resolution of probe history (ADR-0015).
const ProbeStep = time.Minute

var labelName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// Sample is one evaluation of a range query.
type Sample struct {
	Time  time.Time
	Value float64
}

// ProbeQuery returns the PromQL that reads one target's probe results:
//
//	min by (<label>) (min_over_time(probe_success{<label>="<target>"}[<range>]))
//
// The target is written as a quoted string literal (PromQL reads Go's escapes),
// so a quote or backslash in it cannot change the query.
func ProbeQuery(label, target string, rng time.Duration) (string, error) {
	if !labelName.MatchString(label) {
		return "", fmt.Errorf("probe label %q is not a Prometheus label name", label)
	}
	if rng < time.Minute || rng%time.Minute != 0 {
		return "", fmt.Errorf("probe range must be a whole number of minutes, at least 1m, got %s", rng)
	}
	return fmt.Sprintf("min by (%s) (min_over_time(probe_success{%s=%s}[%s]))",
		label, label, strconv.Quote(target), formatDuration(rng)), nil
}

// ProbeSuccess evaluates ProbeQuery at every ProbeStep from start to end
// (both moved down to a whole minute), using the usual chunking. Several
// series (which min by should already have combined) are combined here too:
// each time keeps its lowest value, so a failure seen by any prober counts.
// Samples are in time order; a time with no sample is missing from the result.
func (c *Client) ProbeSuccess(ctx context.Context, label, target string, rng time.Duration, start, end time.Time) ([]Sample, []string, error) {
	q, err := ProbeQuery(label, target, rng)
	if err != nil {
		return nil, nil, err
	}
	first, last := start.Truncate(ProbeStep), end.Truncate(ProbeStep)
	ss, warns, err := c.queryRange(ctx, q, first, last, ProbeStep)
	if err != nil {
		return nil, warns, fmt.Errorf("probe query: %w", err)
	}
	lowest := map[int64]float64{}
	for _, s := range ss {
		for _, p := range s.points {
			k := p.t.UnixMilli()
			if v, ok := lowest[k]; !ok || p.v < v {
				lowest[k] = p.v
			}
		}
	}
	out := make([]Sample, 0, len(lowest))
	for _, k := range slices.Sorted(maps.Keys(lowest)) {
		out = append(out, Sample{Time: time.UnixMilli(k).UTC(), Value: lowest[k]})
	}
	return out, warns, nil
}
