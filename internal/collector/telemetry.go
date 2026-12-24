package collector

import (
	"context"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
)

// The analysis stage reads more than timeline events from observability
// backends: error samples to fingerprint and request counts to check for a
// traffic surge. A backend provides each capability through the interfaces
// below (ADR-0008, ADR-0012), so the analysis does not depend on any one
// backend.

// TrafficBucket is the request and error count for one service in one
// fixed-size time bucket. Its fields mirror traffic.Bucket so backends can
// return it without importing internal/traffic.
type TrafficBucket struct {
	Start    time.Time `json:"start"`
	Requests int       `json:"requests"`
	Errors   int       `json:"errors"`
}

// ErrorSample is one error (a failed span or an error log record) read from a
// backend. Its fields mirror fingerprint.Sample so the analysis can classify it
// without backends importing internal/fingerprint.
type ErrorSample struct {
	ID            string            `json:"id,omitempty"` // span_id for traces, id for logs
	TraceID       string            `json:"trace_id,omitempty"`
	SpanID        string            `json:"span_id,omitempty"`
	Signal        string            `json:"signal"` // "traces" or "logs"
	Time          time.Time         `json:"time"`   // UTC
	Service       string            `json:"service"`
	Outbound      bool              `json:"outbound,omitempty"`
	HTTPStatus    int               `json:"http_status,omitempty"`
	ServerAddress string            `json:"server_address,omitempty"`
	Peer          string            `json:"peer,omitempty"` // host or provider a log says it called (ADR-0024)
	ExceptionType string            `json:"exception_type,omitempty"`
	Message       string            `json:"message,omitempty"`
	Attrs         map[string]string `json:"attrs,omitempty"`
}

// TrafficSource returns request and error counts per service in step-wide
// buckets across w. A bucket with no data is left out rather than reported as
// zero. Warnings are non-fatal notes for the user; an error may come with
// partial results.
type TrafficSource interface {
	Name() string
	TrafficBuckets(ctx context.Context, w event.Window, step time.Duration) (map[string][]TrafficBucket, []string, error)
}

// ErrorSource returns the error samples recorded in w, for fingerprinting.
// Warnings and partial results work as for TrafficSource. The error matches
// ErrTruncated only when the samples are usable but not all of them.
type ErrorSource interface {
	Name() string
	ErrorSamples(ctx context.Context, w event.Window) ([]ErrorSample, []string, error)
}

// LogsOnlySource is an ErrorSource whose samples are all log records. No
// client span then shows which host a failed call went to, so the verdict
// claims less (ADR-0024).
type LogsOnlySource interface {
	ErrorSource
	ErrorsAreLogsOnly()
}

// LogsOnly reports whether s returns only log records. A nil source returns
// nothing, so it is not logs only.
func LogsOnly(s ErrorSource) bool {
	_, ok := s.(LogsOnlySource)
	return ok
}
