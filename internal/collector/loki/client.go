package loki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/redact"
)

const (
	// Source is the value of Event.Source for events from this package, and
	// its name as an error source.
	Source = "loki"

	// DefaultServiceLabel is the label that names the service when none is
	// configured. Loki 3 sets it on every stream.
	DefaultServiceLabel = "service_name"

	// DefaultQuery selects the error logs of every service. detected_level is
	// Loki 3's own reading of the severity, a level field or the line.
	DefaultQuery = `{service_name=~".+"} | detected_level=~"error|critical|fatal"`

	// defaultPageLimit is the most entries Loki returns for one request
	// unless its max_entries_limit_per_query is changed. fallbackPageLimit is
	// tried once on a server that allows fewer.
	defaultPageLimit  = 5000
	fallbackPageLimit = 1000

	userAgent      = "wasitus"
	defaultMaxBody = 32 << 20 // 32 MiB per response
)

var (
	// ErrUnauthorized is returned when the server answers 401. Loki also does
	// so when it needs a tenant and got none ("no org id").
	ErrUnauthorized = errors.New("unauthorized: check the Loki credentials, and the tenant if this Loki has several")

	// ErrForbidden is returned when the server answers 403.
	ErrForbidden = errors.New("forbidden: the Loki credentials lack read access")

	// errTooLarge is returned for a response over maxBody. The time range is
	// then split.
	errTooLarge = errors.New("response is larger")

	// errEntryLimit is returned when a request asked for more entries than
	// the server allows.
	errEntryLimit = errors.New("too many entries asked for")
)

// Options configure a Client. Only URL is required.
type Options struct {
	URL string

	// Tenant is sent as X-Scope-OrgID when set.
	Tenant string

	// BearerToken, or else BasicUser and BasicPassword, authenticate each
	// request. Leave all empty for a server without authentication.
	BearerToken   string
	BasicUser     string
	BasicPassword string

	// ServiceLabel names the service of a log; DefaultServiceLabel when empty.
	ServiceLabel string

	// Query is the LogQL log query that selects errors; DefaultQuery when
	// empty.
	Query string

	// PeerField names the log field that holds the host or provider a failed
	// call went to. Empty means no field does. See ErrorSample.Peer.
	PeerField string
}

// Client talks to one Loki server. It is safe for concurrent use once
// constructed.
type Client struct {
	base      *url.URL
	opts      Options
	http      *http.Client
	pageLimit int
	maxBody   int64
}

// NewClient returns a read-only client. httpClient nil uses
// http.DefaultClient. Redirects to another host, or from https to http, are
// refused so credentials never leave the configured server.
func NewClient(opts Options, httpClient *http.Client) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(opts.URL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("loki: URL %q must be an http or https URL", opts.URL)
	}
	if opts.BearerToken != "" && (opts.BasicUser != "" || opts.BasicPassword != "") {
		return nil, errors.New("loki: use a bearer token or basic auth, not both")
	}
	if opts.ServiceLabel == "" {
		opts.ServiceLabel = DefaultServiceLabel
	}
	if strings.TrimSpace(opts.Query) == "" {
		opts.Query = DefaultQuery
	}
	// "service.name" and "peer.service" are how OpenTelemetry writes them.
	opts.ServiceLabel, opts.PeerField = labelName(opts.ServiceLabel), labelName(opts.PeerField)
	if base.Path == "" {
		base.Path = "/"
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
	return &Client{base: base, opts: opts, http: &clientCopy, pageLimit: defaultPageLimit, maxBody: defaultMaxBody}, nil
}

// Name returns Source, so the client can serve as a collector.ErrorSource.
func (c *Client) Name() string { return Source }

// ErrorsAreLogsOnly marks the client as a collector.LogsOnlySource.
func (c *Client) ErrorsAreLogsOnly() {}

// queryRange reads up to limit entries of r, oldest first.
func (c *Client) queryRange(ctx context.Context, r timeRange, limit int) (page, error) {
	u := c.base.JoinPath("loki", "api", "v1", "query_range")
	u.RawQuery = url.Values{
		"query":     {c.opts.Query},
		"start":     {strconv.FormatInt(r.start, 10)},
		"end":       {strconv.FormatInt(r.end, 10)},
		"limit":     {strconv.Itoa(limit)},
		"direction": {"forward"},
	}.Encode()
	body, err := c.get(ctx, u)
	if err != nil {
		return page{}, fmt.Errorf("GET %s: %w", u.Path, err)
	}
	p, err := decodeStreams(body)
	if err != nil {
		return page{}, fmt.Errorf("GET %s: %w", u.Path, err)
	}
	return p, nil
}

func (c *Client) get(ctx context.Context, u *url.URL) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if c.opts.Tenant != "" {
		req.Header.Set("X-Scope-OrgID", c.opts.Tenant)
	}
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
		return nil, fmt.Errorf("%w than %d bytes", errTooLarge, c.maxBody)
	}
	if err := checkStatus(resp.StatusCode, body); err != nil {
		return nil, err
	}
	return body, nil
}

func checkStatus(code int, body []byte) error {
	if code >= 200 && code <= 299 {
		return nil
	}
	msg := errorMessage(body)
	var kind error
	switch {
	case code == http.StatusUnauthorized:
		kind = ErrUnauthorized
	case code == http.StatusForbidden:
		kind = ErrForbidden
	case code == http.StatusBadRequest && strings.Contains(msg, "max entries limit"):
		return fmt.Errorf("HTTP %d: %w: %s", code, errEntryLimit, msg)
	case msg == "":
		return fmt.Errorf("HTTP %d: %s", code, http.StatusText(code))
	default:
		return fmt.Errorf("HTTP %d: %s", code, msg)
	}
	if msg == "" {
		return kind
	}
	return fmt.Errorf("%w (%s)", kind, msg)
}

// errorMessage returns the reason in an error answer. Loki writes plain text;
// a gateway in front of it may write JSON, or an HTML page that says nothing.
func errorMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	msg := string(body)
	if json.Unmarshal(body, &e) == nil {
		msg = e.Message
		if msg == "" {
			msg = e.Error
		}
	}
	if msg = clean(msg); strings.HasPrefix(msg, "<") {
		return ""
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

// labelName writes a field's name the way Loki does: every character a label
// cannot hold becomes an underscore ("exception.type" is "exception_type").
func labelName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || '0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' {
			return r
		}
		return '_'
	}, strings.TrimSpace(s))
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
