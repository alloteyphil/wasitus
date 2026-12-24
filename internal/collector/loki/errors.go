package loki

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

const (
	// maxPages caps the requests of one ErrorSamples call, so a dense burst
	// cannot multiply them.
	maxPages = 50

	// maxJSONDepth is how deep a JSON line's nested objects are read.
	maxJSONDepth = 8
)

// timeRange is a range still to read, in Unix nanoseconds. As in Loki, start
// is inside it and end is not.
type timeRange struct{ start, end int64 }

// entry is one log line with its stream's labels, which hold the structured
// metadata too.
type entry struct {
	time   time.Time
	line   string
	labels map[string]string
}

// page is one answer.
type page struct {
	entries []entry
	total   int // entries in the answer, unreadable ones included
}

// ErrorSamples implements collector.ErrorSource: every log the query selects
// in w, oldest first. When a page is full, or too large to read, its time
// range is split in half (ADR-0007). Ranges are read level by level, so when
// maxPages runs out the samples still cover all of w; the error is then
// collector.ErrTruncated. Samples read before any error are returned with it.
func (c *Client) ErrorSamples(ctx context.Context, w event.Window) ([]collector.ErrorSample, []string, error) {
	// A window holds both its ends; Loki leaves out the end.
	entries, warns, err := c.read(ctx, timeRange{w.From.UnixNano(), w.To.UnixNano() + 1})
	samples := make([]collector.ErrorSample, 0, len(entries))
	unnamed := 0
	for _, e := range entries {
		if !w.Contains(e.time) {
			continue
		}
		s := c.sample(e)
		if s.Service == "" {
			unnamed++
		}
		samples = append(samples, s)
	}
	if unnamed > 0 {
		warns = append(warns, fmt.Sprintf("%d error log(s) have no %s label, so their service is not known", unnamed, c.opts.ServiceLabel))
	}
	slices.SortStableFunc(samples, func(a, b collector.ErrorSample) int {
		return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.Service, b.Service),
			cmp.Compare(a.SpanID, b.SpanID), cmp.Compare(a.Message, b.Message))
	})
	return samples, warns, err
}

// read returns the entries of all.
func (c *Client) read(ctx context.Context, all timeRange) (out []entry, warns []string, err error) {
	if all.end <= all.start {
		return nil, nil, nil
	}
	limit, skipped, truncated := c.pageLimit, 0, false
	budget := maxPages - 1 // the first request; a split reserves both halves
	for todo := []timeRange{all}; len(todo) > 0; todo = todo[1:] {
		r := todo[0]
		p, err := c.queryRange(ctx, r, limit)
		if errors.Is(err, errEntryLimit) && limit > fallbackPageLimit {
			limit = fallbackPageLimit
			budget--
			p, err = c.queryRange(ctx, r, limit)
		}
		tooLarge := errors.Is(err, errTooLarge)
		if err != nil && !tooLarge {
			return out, warns, err
		}
		if tooLarge || p.total >= limit {
			if r.end-r.start > 1 && budget >= 2 {
				budget -= 2
				mid := r.start + (r.end-r.start)/2
				todo = append(todo, timeRange{r.start, mid}, timeRange{mid, r.end})
				continue
			}
			if tooLarge {
				return out, warns, err // nothing was read for this range
			}
			truncated = true
		}
		out = append(out, p.entries...)
		skipped += p.total - len(p.entries)
	}
	if skipped > 0 {
		warns = append(warns, fmt.Sprintf("%d log(s) could not be read and were skipped", skipped))
	}
	if truncated {
		warns = append(warns, fmt.Sprintf("there are more error logs than %d requests of %d can read; narrow the window or the query", maxPages, limit))
		return out, warns, fmt.Errorf("error logs: %w", collector.ErrTruncated)
	}
	return out, warns, nil
}

// decodeStreams reads a query_range answer. An entry that is not a timestamp
// and a line is left out and only counted; a malformed answer is an error.
func decodeStreams(body []byte) (page, error) {
	var resp struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return page{}, fmt.Errorf("decode response: %w", err)
	}
	if resp.Status != "success" {
		return page{}, fmt.Errorf("query failed: status %q", clean(resp.Status))
	}
	if resp.Data.ResultType != "streams" {
		return page{}, fmt.Errorf("the query returns %q, not log lines: use a log query, without functions such as rate or count_over_time",
			clean(resp.Data.ResultType))
	}
	var streams []struct {
		Stream map[string]string   `json:"stream"`
		Values [][]json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(resp.Data.Result, &streams); err != nil {
		return page{}, fmt.Errorf("decode streams: %w", err)
	}
	var p page
	for _, s := range streams {
		p.total += len(s.Values)
		for _, v := range s.Values {
			if e, ok := parseEntry(v); ok {
				e.labels = s.Stream
				p.entries = append(p.entries, e)
			}
		}
	}
	return p, nil
}

// parseEntry reads ["unix nanoseconds", "line"].
func parseEntry(v []json.RawMessage) (entry, bool) {
	var ts, line string
	if len(v) < 2 || json.Unmarshal(v[0], &ts) != nil || json.Unmarshal(v[1], &line) != nil {
		return entry{}, false
	}
	ns, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || ns <= 0 {
		return entry{}, false
	}
	return entry{time: time.Unix(0, ns).UTC(), line: line}, true
}

// sample turns a log into an error sample. Its fields are the labels and, for
// a JSON line, the line's own; a label wins over a line's field.
func (c *Client) sample(e entry) collector.ErrorSample {
	fields := jsonFields(e.line)
	message := e.line
	if fields != nil {
		// The keys of a JSON line are not words of the error.
		message = first(fields, "msg", "message")
	}
	all := make(map[string]string, len(e.labels)+len(fields))
	maps.Copy(all, fields)
	maps.Copy(all, e.labels)

	message = clean(message)
	detail := clean(first(all, "exception_message", "error", "error_message", "err", "err_message"))
	switch {
	case message == "":
		message = detail
	case !strings.Contains(message, detail):
		message += ": " + detail
	}
	if message == "" {
		message = clean(e.line)
	}

	peer := ""
	if c.opts.PeerField != "" {
		peer = clean(all[c.opts.PeerField])
	}
	return collector.ErrorSample{
		TraceID:       clean(all["trace_id"]),
		SpanID:        clean(all["span_id"]),
		Signal:        "logs",
		Time:          e.time,
		Service:       clean(all[c.opts.ServiceLabel]),
		HTTPStatus:    httpStatus(first(all, "http_response_status_code", "http_status_code")),
		ExceptionType: clean(first(all, "exception_type", "error_type", "err_type")),
		Message:       message,
		Peer:          peer,
		Attrs:         all,
	}
}

// jsonFields returns the fields of a line that is one JSON object, named as
// Loki's json parser names them: a nested field after its path, joined with
// underscores. Arrays are left out. It returns nil for any other line.
func jsonFields(line string) map[string]string {
	if !strings.HasPrefix(strings.TrimSpace(line), "{") {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(line)))
	dec.UseNumber() // an ID must not lose digits
	var obj map[string]any
	if dec.Decode(&obj) != nil || dec.More() {
		return nil
	}
	out := make(map[string]string, len(obj))
	flatten(out, "", obj, maxJSONDepth)
	return out
}

func flatten(out map[string]string, prefix string, obj map[string]any, depth int) {
	// In order, so of two names that become the same the first always wins.
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		name, value := prefix+labelName(k), ""
		switch v := obj[k].(type) {
		case string:
			value = v
		case json.Number:
			value = v.String()
		case bool:
			value = strconv.FormatBool(v)
		case map[string]any:
			if depth > 1 {
				flatten(out, name+"_", v, depth-1)
			}
			continue
		default:
			continue
		}
		if _, taken := out[name]; !taken {
			out[name] = value
		}
	}
}

// first returns the first of the named fields that is not blank.
func first(fields map[string]string, names ...string) string {
	for _, n := range names {
		if v := fields[n]; strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// httpStatus reads a status code, or returns 0.
func httpStatus(s string) int {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || f < 100 || f > 599 {
		return 0
	}
	return int(f)
}
