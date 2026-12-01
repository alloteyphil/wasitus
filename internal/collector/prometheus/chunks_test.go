package prometheus

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
)

// Regression (1 Dec 2026 bug hunt): an alert firing continuously across a query_range chunk boundary must be
// one FIRED and one RESOLVED, not split in two.
func TestAlertAcrossChunkBoundaryIsOneRun(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	fireFrom := t0.Add(time.Hour)
	fireTo := t0.Add(7*24*time.Hour + 12*time.Hour) // spans minute 10000
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s, _ := strconv.ParseFloat(r.Form.Get("start"), 64)
		e, _ := strconv.ParseFloat(r.Form.Get("end"), 64)
		var vals []string
		for ts := int64(s); ts <= int64(e); ts += 60 {
			tt := time.Unix(ts, 0)
			if !tt.Before(fireFrom) && !tt.After(fireTo) {
				vals = append(vals, fmt.Sprintf(`[%d,"1"]`, ts))
			}
		}
		res := "[]"
		if len(vals) > 0 {
			res = `[{"metric":{"__name__":"ALERTS","alertname":"HighErrors","alertstate":"firing","job":"api"},"values":[` + strings.Join(vals, ",") + `]}]`
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":%s}}`, res)
	}))
	defer srv.Close()
	c, err := NewClient(Options{URL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	evs, _, err := c.Alerts(context.Background(), event.Window{From: t0, To: t0.Add(8 * 24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		t.Logf("%s %s", e.Time.Format(time.RFC3339), e.Title)
	}
	if len(evs) != 2 {
		t.Fatalf("got %d events, want 2 (one FIRED, one RESOLVED)", len(evs))
	}
}
