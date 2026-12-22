package prometheus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
)

// TestSlowQueryIsNotFatal: a slow ALERTS query must not make the analysis
// drop Prometheus as its traffic source.
func TestSlowQueryIsNotFatal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	c, err := New(Options{URL: srv.URL}, true, &http.Client{Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	if _, err := c.Collect(context.Background(), event.Window{From: from, To: from.Add(time.Hour)}); err == nil || IsFatal(err) {
		t.Errorf("err = %v, want a timeout that is not fatal", err)
	}
}
