package collector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRequestError(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	timeout := fmt.Errorf("GET /x: %w", context.DeadlineExceeded)
	other := errors.New("connection refused")

	if err := RequestError(context.Background(), timeout); errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "request timed out: GET /x") {
		t.Errorf("one slow request = %v, want an error that is not the run's deadline", err)
	}
	if err := RequestError(expired, timeout); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expired run = %v, want it to stay a deadline error", err)
	}
	if err := RequestError(context.Background(), other); err != other { //nolint:errorlint // identity is the point
		t.Errorf("other error = %v, want it unchanged", err)
	}
}
