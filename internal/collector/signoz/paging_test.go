package signoz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
)

// rawServer answers raw queries with rows(start, end) and everything else
// with an empty object. ruleDelay is how long rule "slow" takes to answer.
func rawServer(t *testing.T, ruleDelay time.Duration, rows func(signal string, start, end int64) (int, []map[string]any)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/rules" && ruleDelay > 0:
			fmt.Fprint(w, `{"data":{"rules":[{"id":"slow"}],"total":1}}`)
		case strings.Contains(r.URL.Path, "/rules/slow/"):
			select {
			case <-time.After(ruleDelay):
			case <-r.Context().Done():
			}
		case r.URL.Path == "/api/v5/query_range":
			var req queryRangeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
			}
			status, got := rows(req.CompositeQuery.Queries[0].Spec.Signal, req.Start, req.End)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": map[string]any{
				"results": []any{map[string]any{"rows": got}}}}})
		default:
			fmt.Fprint(w, `{"data":{}}`)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, "", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func spanRow(id string, ms int64) map[string]any {
	return map[string]any{"timestamp": time.UnixMilli(ms).UTC().Format(time.RFC3339Nano),
		"data": map[string]any{"span_id": id, "status_message": strings.Repeat("x", 200)}}
}

// TestOversizedPageIsSplit: a page over the size limit is read in smaller
// time ranges instead of failing.
func TestOversizedPageIsSplit(t *testing.T) {
	const spans = 40
	step := winEnd.Sub(winStart).Milliseconds() / spans
	c := rawServer(t, 0, func(_ string, start, end int64) (int, []map[string]any) {
		var out []map[string]any
		for i := range int64(spans) {
			if ms := winStart.UnixMilli() + i*step; ms >= start && ms <= end {
				out = append(out, spanRow(fmt.Sprint(i), ms))
			}
		}
		return http.StatusOK, out
	})
	c.maxBody = 4000 // about 13 spans
	samples, _, err := c.ErrorSpans(context.Background(), testWindow(t))
	if err != nil || len(samples) != spans {
		t.Errorf("got %d samples, err %v; want all %d", len(samples), err, spans)
	}
}

// TestTruncatedSamplesCoverTheWindow: when the page budget runs out, the
// samples read come from all of the window, not only its start.
func TestTruncatedSamplesCoverTheWindow(t *testing.T) {
	dense := func(_ string, start, end int64) (int, []map[string]any) {
		return http.StatusOK, []map[string]any{spanRow(fmt.Sprint(start), start), spanRow(fmt.Sprint(end-1), end-1)}
	}
	c := rawServer(t, 0, dense)
	c.rawPageLimit = 2
	samples, warns, err := c.ErrorSamples(context.Background(), testWindow(t))
	if !errors.Is(err, collector.ErrTruncated) || len(warns) == 0 {
		t.Fatalf("err = %v, warnings %v; want ErrTruncated and a warning", err, warns)
	}
	quarters := map[int]int{}
	for _, s := range samples {
		quarters[int(4*s.Time.Sub(winStart)/winEnd.Sub(winStart))]++
	}
	for q := range 4 {
		if quarters[q] < len(samples)/8 {
			t.Errorf("quarter %d of the window has %d of %d samples: %v", q, quarters[q], len(samples), quarters)
		}
	}
	// The timeline is still right, so this is a warning, not a failure.
	if _, err := (&Collector{client: c}).Collect(context.Background(), testWindow(t)); err != nil {
		t.Errorf("Collect() error = %v, want none", err)
	}
}

// TestFailureOutranksTruncation: one signal cut short and the other never
// read is a failure, whichever way round.
func TestFailureOutranksTruncation(t *testing.T) {
	for _, broken := range []string{"traces", "logs"} {
		c := rawServer(t, 0, func(signal string, start, end int64) (int, []map[string]any) {
			if signal == broken {
				return http.StatusInternalServerError, nil
			}
			return http.StatusOK, []map[string]any{spanRow(fmt.Sprint(start), start), spanRow(fmt.Sprint(end-1), end-1)}
		})
		c.rawPageLimit = 2
		if _, _, err := c.ErrorSamples(context.Background(), testWindow(t)); err == nil || errors.Is(err, collector.ErrTruncated) {
			t.Errorf("%s broken: err = %v, want the failure and not ErrTruncated", broken, err)
		}
	}
}

// TestSlowRuleDoesNotStopTheRun: one request's own timeout is that request's
// failure; the error spans are still read.
func TestSlowRuleDoesNotStopTheRun(t *testing.T) {
	c := rawServer(t, 5*time.Second, func(_ string, start, _ int64) (int, []map[string]any) {
		return http.StatusOK, []map[string]any{spanRow("a", start)}
	})
	c.http.Timeout = 200 * time.Millisecond
	events, err := (&Collector{client: c}).Collect(context.Background(), testWindow(t))
	if err == nil || !strings.Contains(err.Error(), "request timed out") || isFatalAuthOrContext(err) {
		t.Errorf("err = %v, want a request timeout that is not fatal", err)
	}
	if len(events) == 0 {
		t.Error("the error spans were not read after the slow rule")
	}
}
