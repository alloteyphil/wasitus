package loki

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

func newCollector(t *testing.T, c *Client) *Collector {
	t.Helper()
	col, err := New(Options{URL: "http://loki.test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	col.client = c
	return col
}

func TestCollect(t *testing.T) {
	at := func(m int) string { return strconv.FormatInt(t0.Add(time.Duration(m)*time.Minute).UnixNano(), 10) }
	values := [][2]string{}
	for m := range 6 {
		values = append(values, [2]string{at(10 + m), "could not save the order"})
	}
	body := streams(
		stream{map[string]string{"service_name": "orders-service", "exception_type": "*db.Error"}, values},
		stream{map[string]string{"service_name": "wallet-service"}, [][2]string{{at(5), strings.Repeat("word ", 40)}}})

	col := newCollector(t, newClient(t, answer(200, body), Options{}))
	events, err := col.Collect(ctx, win)
	if err != nil || len(events) != 2 || len(col.Warnings()) != 0 || col.Name() != "loki" || col.Client().Name() != "loki" {
		t.Fatalf("events %+v, warnings %q, err %v", events, col.Warnings(), err)
	}
	end := t0.Add(15 * time.Minute)
	want := event.Event{
		ID: "loki:errors:orders-service:" + strconv.FormatInt(t0.Add(10*time.Minute).UnixMilli(), 10), Time: t0.Add(10 * time.Minute), End: &end,
		Kind: event.KindSymptom, Source: "loki", Service: "orders-service", Title: "6 error logs (could not save the order)",
		Severity: event.SeverityCritical, Attrs: map[string]string{"signal": "logs", "error_count": "6", "exception_type": "*db.Error"},
	}
	if !reflect.DeepEqual(events[0], want) {
		t.Errorf("got  %+v\nwant %+v", events[0], want)
	}
	if e := events[1]; e.End != nil || e.Severity != event.SeverityWarning || !strings.HasPrefix(e.Title, "1 error log (word ") || len(e.Title) > 125 {
		t.Errorf("one error: %+v", e)
	}
	for _, e := range events {
		if err := e.Validate(); err != nil {
			t.Error(err)
		}
	}
}

func TestCollectProblems(t *testing.T) {
	burst := &fakeLoki{times: slices.Repeat([]int64{t0.UnixNano()}, 20), line: "x", maxLimit: 10}
	c := newClient(t, burst, Options{})
	c.pageLimit = 10
	col := newCollector(t, c)
	if events, err := col.Collect(ctx, win); err != nil || len(events) != 1 || len(col.Warnings()) != 1 {
		t.Errorf("truncated: %d events, warnings %q, err %v; want one of each and no error", len(events), col.Warnings(), err)
	}
	col = newCollector(t, newClient(t, answer(401, "no org id"), Options{}))
	if events, err := col.Collect(ctx, win); !IsFatal(err) || len(events) != 0 {
		t.Errorf("unauthorized: %v, %v", events, err)
	}
	if got := title(make([]collector.ErrorSample, 2)); got != "2 error logs" {
		t.Errorf("title with no message: %q", got)
	}
}
