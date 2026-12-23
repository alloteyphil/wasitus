package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/redact"
)

const (
	// Source is the value of Event.Source for events from this package, and
	// its name as a traffic source.
	Source = "prometheus"

	// DefaultServiceLabel is the label that names the service when none is
	// configured: the scrape job, which Prometheus's OTLP receiver also sets
	// from service.name.
	DefaultServiceLabel = "job"

	// BucketPlaceholder in a query is replaced with the bucket width.
	BucketPlaceholder = "$bucket"

	// maxPoints is the most points one query_range may return per series.
	// Prometheus refuses more than 11,000; staying below leaves room for
	// servers with a lower limit.
	maxPoints = 10000

	userAgent      = "wasitus"
	defaultMaxBody = 32 << 20 // 32 MiB per response
)

var (
	// ErrUnauthorized is returned when the server answers 401.
	ErrUnauthorized = errors.New("unauthorized: check the Prometheus credentials")

	// ErrForbidden is returned when the server answers 403.
	ErrForbidden = errors.New("forbidden: the Prometheus credentials lack read access")
)

// Options configure a Client. Only URL is required.
type Options struct {
	URL string

	// BearerToken, or else BasicUser and BasicPassword, authenticate each
	// request. Leave all empty for a server without authentication.
	BearerToken   string
	BasicUser     string
	BasicPassword string

	// ServiceLabel names the service on traffic series and alerts;
	// DefaultServiceLabel when empty.
	ServiceLabel string

	// Requests and Errors are PromQL returning one count per service per
	// bucket, with BucketPlaceholder for the bucket width. Both empty uses
	// DefaultQueries(ServiceLabel).
	Requests string
	Errors   string

	// Now is the clock. Alerts reads nothing later than it, so an alert that
	// is firing now is not shown as resolved when the window ends in the
	// future. Nil reads up to the window's end.
	Now func() time.Time
}

// DefaultQueries returns the requests and errors expressions for
// OpenTelemetry HTTP server metrics, grouped by label.
func DefaultQueries(label string) (requests, errorsExpr string) {
	const metric = "http_server_request_duration_seconds_count"
	requests = fmt.Sprintf("sum by (%s) (increase(%s[%s]))", label, metric, BucketPlaceholder)
	errorsExpr = fmt.Sprintf(`sum by (%s) (increase(%s{http_response_status_code=~"5.."}[%s]))`, label, metric, BucketPlaceholder)
	return requests, errorsExpr
}

// Client talks to one Prometheus-compatible server. It is safe for concurrent
// use once constructed.
type Client struct {
	base     *url.URL
	opts     Options
	http     *http.Client
	maxBody  int64
	requests string
	errors   string
}

// NewClient returns a read-only client. httpClient nil uses
// http.DefaultClient. Redirects to another host, or from https to http, are
// refused so credentials never leave the configured server.
func NewClient(opts Options, httpClient *http.Client) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(opts.URL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("prometheus: URL %q must be an http or https URL", opts.URL)
	}
	if opts.BearerToken != "" && (opts.BasicUser != "" || opts.BasicPassword != "") {
		return nil, errors.New("prometheus: use a bearer token or basic auth, not both")
	}
	if (opts.Requests == "") != (opts.Errors == "") {
		return nil, errors.New("prometheus: set both the requests and errors queries, or neither")
	}
	if opts.ServiceLabel == "" {
		opts.ServiceLabel = DefaultServiceLabel
	}
	requests, errorsExpr := opts.Requests, opts.Errors
	if requests == "" {
		requests, errorsExpr = DefaultQueries(opts.ServiceLabel)
	}
	for name, q := range map[string]string{"requests": requests, "errors": errorsExpr} {
		if !strings.Contains(q, BucketPlaceholder) {
			return nil, fmt.Errorf("prometheus: the %s query must use %s for the bucket width", name, BucketPlaceholder)
		}
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	clientCopy := *httpClient
	prev := clientCopy.CheckRedirect
	clientCopy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !strings.EqualFold(req.URL.Host, base.Host) {
			return fmt.Errorf("refusing cross-host redirect to %s", req.URL.Host)
		}
		if base.Scheme == "https" && !strings.EqualFold(req.URL.Scheme, "https") {
			return fmt.Errorf("refusing redirect downgrade to %s", req.URL.Scheme)
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &Client{
		base: base, opts: opts, http: &clientCopy, maxBody: defaultMaxBody,
		requests: requests, errors: errorsExpr,
	}, nil
}

// Name returns Source, so the client can serve as a collector.TrafficSource.
func (c *Client) Name() string { return Source }

// series is one result series of a range query.
type series struct {
	labels map[string]string
	points []point
}

type point struct {
	t time.Time
	v float64
}

// apiResponse is the envelope every Prometheus API answer uses.
type apiResponse struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
	Warnings  []string        `json:"warnings"`
	Infos     []string        `json:"infos"`
}

type matrixData struct {
	ResultType string `json:"resultType"`
	Result     []struct {
		Metric map[string]string `json:"metric"`
		Values [][2]any          `json:"values"`
	} `json:"result"`
}

// queryRange evaluates query at start, start+step, ... up to end, splitting
// the range so no single request asks for more than maxPoints points.
func (c *Client) queryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]series, []string, error) {
	if step <= 0 {
		return nil, nil, fmt.Errorf("step must be positive, got %s", step)
	}
	if end.Before(start) {
		return nil, nil, nil
	}
	var all []series
	var warns []string
	chunk := time.Duration(maxPoints-1) * step
	for from := start; !from.After(end); from = from.Add(chunk + step) {
		to := from.Add(chunk)
		if to.After(end) {
			to = end
		}
		got, w, err := c.queryRangeOnce(ctx, query, from, to, step)
		warns = append(warns, w...)
		if err != nil {
			return all, warns, err
		}
		all = append(all, got...)
	}
	return mergeSeries(all), warns, nil
}

// mergeSeries joins series with the same labels, which queryRange gets once
// per chunk: left split, one alert firing across a chunk boundary read as two
// runs (a false RESOLVED and FIRED at the boundary). Order is first seen.
func mergeSeries(in []series) []series {
	var out []series
	index := make(map[string]int, len(in))
	for _, s := range in {
		var b strings.Builder
		for _, k := range slices.Sorted(maps.Keys(s.labels)) {
			fmt.Fprintf(&b, "%s\x00%s\x00", k, s.labels[k])
		}
		key := b.String()
		if i, ok := index[key]; ok {
			out[i].points = append(out[i].points, s.points...)
			continue
		}
		index[key] = len(out)
		out = append(out, series{labels: s.labels, points: slices.Clone(s.points)})
	}
	return out
}

func (c *Client) queryRangeOnce(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]series, []string, error) {
	form := url.Values{
		"query": {query},
		"start": {formatUnix(start)},
		"end":   {formatUnix(end)},
		"step":  {strconv.FormatFloat(step.Seconds(), 'f', -1, 64)},
	}
	u := c.base.JoinPath("api", "v1", "query_range")
	body, err := c.post(ctx, u, form)
	if err != nil {
		return nil, nil, fmt.Errorf("POST %s: %w", u.Path, err)
	}
	return decodeMatrix(body)
}

// decodeMatrix reads a query_range answer. Points that are not finite numbers
// are dropped with a warning; a malformed answer is an error.
func decodeMatrix(body []byte) ([]series, []string, error) {
	var resp apiResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, nil, fmt.Errorf("decode response: %w", err)
	}
	warns := cleanAll(append(resp.Warnings, resp.Infos...))
	if resp.Status != "success" {
		return nil, warns, fmt.Errorf("query failed: %s", errorMessage(resp))
	}
	var data matrixData
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return nil, warns, fmt.Errorf("decode data: %w", err)
	}
	if data.ResultType != "matrix" {
		return nil, warns, fmt.Errorf("expected a matrix result, got %q", data.ResultType)
	}
	out := make([]series, 0, len(data.Result))
	dropped := 0
	for _, r := range data.Result {
		s := series{labels: r.Metric, points: make([]point, 0, len(r.Values))}
		for _, v := range r.Values {
			p, ok := parsePoint(v)
			if !ok {
				dropped++
				continue
			}
			s.points = append(s.points, p)
		}
		out = append(out, s)
	}
	if dropped > 0 {
		warns = append(warns, fmt.Sprintf("%d point(s) were not finite numbers and were skipped", dropped))
	}
	return out, warns, nil
}

// parsePoint reads [unix seconds, "value"].
func parsePoint(v [2]any) (point, bool) {
	ts, ok := v[0].(float64)
	if !ok || math.IsNaN(ts) || math.IsInf(ts, 0) || ts <= 0 || ts > 7258118400 { // before 2200
		return point{}, false
	}
	s, ok := v[1].(string)
	if !ok {
		return point{}, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return point{}, false
	}
	sec, frac := math.Modf(ts)
	return point{t: time.Unix(int64(sec), int64(math.Round(frac*1e3))*int64(time.Millisecond)).UTC(), v: f}, true
}

func (c *Client) post(ctx context.Context, u *url.URL, form url.Values) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", userAgent)
	switch {
	case c.opts.BearerToken != "":
		req.Header.Set("Authorization", "Bearer "+c.opts.BearerToken)
	case c.opts.BasicUser != "" || c.opts.BasicPassword != "":
		req.SetBasicAuth(c.opts.BasicUser, c.opts.BasicPassword)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, collector.RequestError(ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", collector.RequestError(ctx, err))
	}
	if int64(len(body)) > c.maxBody {
		return nil, fmt.Errorf("response is larger than %d bytes", c.maxBody)
	}
	switch code := resp.StatusCode; {
	case code >= 200 && code <= 299:
		return body, nil
	case code == http.StatusUnauthorized:
		return nil, ErrUnauthorized
	case code == http.StatusForbidden:
		return nil, ErrForbidden
	default:
		var r apiResponse
		msg := http.StatusText(code)
		if json.Unmarshal(body, &r) == nil && r.Error != "" {
			msg = errorMessage(r)
		}
		return nil, fmt.Errorf("HTTP %d: %s", code, msg)
	}
}

func errorMessage(r apiResponse) string {
	msg := clean(r.Error)
	if msg == "" {
		msg = "no error message"
	}
	if r.ErrorType != "" {
		msg = clean(r.ErrorType) + ": " + msg
	}
	return redact.Truncate(msg, 200)
}

// IsFatal reports whether err means further queries cannot succeed either:
// bad credentials or a cancelled or expired context. One request's own timeout
// is not fatal (collector.RequestError).
func IsFatal(err error) bool {
	return errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrForbidden) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func formatUnix(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1e3, 'f', -1, 64)
}

// formatDuration writes a Prometheus duration: "5m" for whole minutes, else
// whole seconds.
func formatDuration(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%ds", int64(d.Round(time.Second)/time.Second))
}

// clean makes outside text safe to show on one line.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func cleanAll(in []string) []string {
	var out []string
	for _, s := range in {
		if s = redact.Truncate(clean(s), 200); s != "" {
			out = append(out, s)
		}
	}
	return out
}
