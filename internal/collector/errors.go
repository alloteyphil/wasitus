package collector

import (
	"context"
	"errors"
	"fmt"
)

// ErrTruncated is returned by an ErrorSource with samples that are only part
// of the errors in the window, because there were more than it may read. The
// samples cover the whole window but not evenly (ADR-0022).
var ErrTruncated = errors.New("too many errors to read them all")

// RequestError prepares the error of one HTTP request for its caller. When
// only that request ran out of time (the client's own timeout) and ctx is
// still live, the result no longer matches context.DeadlineExceeded, so a
// slow request is not mistaken for the end of the whole run. Any other error
// is returned as it is.
func RequestError(ctx context.Context, err error) error {
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("request timed out: %v", err) //nolint:errorlint // dropping the chain is the point
	}
	return err
}
