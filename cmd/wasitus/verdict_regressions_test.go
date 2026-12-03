package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/traffic"
	"github.com/alloteyphil/wasitus/internal/verdict"
)

// Regression tests for bugs found by the 1 Dec 2026 bug hunt.

func TestRunningUntil(t *testing.T) {
	tw := event.Window{
		From: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 11, 20, 10, 5, 0, 0, time.UTC),
	}
	tests := []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{"zero now", time.Time{}, time.Time{}},
		{"now inside the last bucket", tw.From.Add(3 * time.Minute), tw.From.Add(3 * time.Minute)},
		{"now at the bucket end", tw.To, time.Time{}},
		{"past window", tw.To.Add(7 * 24 * time.Hour), time.Time{}},
		{"now before the window", tw.From.Add(-time.Minute), time.Time{}},
		{"now at the window start", tw.From, time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := runningUntil(tw, tt.now); !got.Equal(tt.want) {
				t.Errorf("runningUntil = %v, want %v", got, tt.want)
			}
		})
	}
}

// flatTraffic builds 100 requests (1 error) per bucket over the aligned
// window and the eight days before it.
func flatTraffic(tw event.Window, step time.Duration) (win, base []collector.TrafficBucket) {
	for ts := tw.From; ts.Before(tw.To); ts = ts.Add(step) {
		win = append(win, collector.TrafficBucket{Start: ts, Requests: 100, Errors: 1})
	}
	for ts := tw.From.Add(-8 * 24 * time.Hour); ts.Before(tw.From); ts = ts.Add(step) {
		base = append(base, collector.TrafficBucket{Start: ts, Requests: 100, Errors: 1})
	}
	return win, base
}

// A past incident window that ends partway through a bucket: the source
// returns that whole, finished bucket, so its expected count must not be
// scaled down. Flat traffic used to become a 10x surge.
func TestPastWindowEndingMidBucketIsNotASpike(t *testing.T) {
	cfg := traffic.DefaultConfig()
	for _, end := range []time.Duration{30 * time.Second, time.Minute} {
		win := event.Window{
			From: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
			To:   time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC).Add(end),
		}
		now := win.To.Add(7 * 24 * time.Hour) // investigated a week later
		tw := alignTrafficWindow(win, cfg.BucketSize)
		winB, baseB := flatTraffic(tw, cfg.BucketSize)
		res, _ := analyzeTraffic(map[string][]collector.TrafficBucket{"api": winB},
			map[string][]collector.TrafficBucket{"api": baseB}, cfg, runningUntil(tw, now))
		if res.IsSpike {
			t.Fatalf("end +%s: flat traffic called a spike: %s", end, res.Reason)
		}
		v := verdict.Decide(verdict.Input{Traffic: res}, verdict.DefaultConfig())
		if v.Side != verdict.SideUnknown {
			t.Fatalf("end +%s: flat traffic gave %s (%s): %v", end, v.Label(), v.Confidence, v.Evidence)
		}
	}
}

// The independent review of the fix above: web surges 10x at a steady 1%
// while a near-idle cron service fails 1 of 9 requests. That one failure must
// not block the surge and get the web deploy blamed at high confidence.
func TestNearIdleFailureDoesNotBlockASurge(t *testing.T) {
	cfg := traffic.DefaultConfig()
	from := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	win := event.Window{From: from, To: from.Add(15 * time.Minute)}
	winB := map[string][]collector.TrafficBucket{}
	baseB := map[string][]collector.TrafficBucket{}
	cronErrors := 1
	for ts := win.From; ts.Before(win.To); ts = ts.Add(cfg.BucketSize) {
		winB["web"] = append(winB["web"], collector.TrafficBucket{Start: ts, Requests: 1000, Errors: 10})
		winB["cron"] = append(winB["cron"], collector.TrafficBucket{Start: ts, Requests: 3, Errors: cronErrors})
		cronErrors = 0
	}
	for ts := win.From.Add(-8 * 24 * time.Hour); ts.Before(win.From); ts = ts.Add(cfg.BucketSize) {
		baseB["web"] = append(baseB["web"], collector.TrafficBucket{Start: ts, Requests: 100, Errors: 1})
		baseB["cron"] = append(baseB["cron"], collector.TrafficBucket{Start: ts, Requests: 3})
	}
	tr, perService := analyzeTraffic(winB, baseB, cfg, time.Time{})

	groups := []fingerprint.Group{{Class: fingerprint.ClassCode, Service: "web",
		Signature: "timeout talking to cache", Count: 30, First: from.Add(time.Minute)}}
	rep := fingerprint.Report{Total: 30, Groups: groups, Shares: map[fingerprint.Class]float64{fingerprint.ClassCode: 1}}
	deploy := event.Event{Kind: event.KindChange, Source: "github", ID: "d1", Service: "web",
		Title: "deploy web", Time: from.Add(-2 * time.Minute), Attrs: map[string]string{"change_type": "deploy"}}

	v := verdict.Decide(verdict.Input{
		Errors:         rep,
		Candidates:     rankChanges([]event.Event{deploy}, startOf([]event.Event{deploy}, rep, win), time.Hour),
		Traffic:        tr,
		ServiceTraffic: perService,
		BaselineErrors: map[fingerprint.Class]int{fingerprint.ClassCode: 3},
	}, verdict.DefaultConfig())
	if v.Side != verdict.SideExternal || v.Cause != verdict.CauseTraffic {
		t.Fatalf("10x surge with one cron failure gave %s (%s): %v", v.Label(), v.Confidence, v.Evidence)
	}
}

// Service "web" has an unrelated surge with steady errors; service "orders"
// has its 5xx rate jump from 1% right after a deploy to orders. The surge on
// web must not clear the orders deploy, also when orders' traffic collapses
// while all of it fails (second review: a window-only volume floor hid it).
func TestSurgeOnOneServiceDoesNotHideErrorsOnAnother(t *testing.T) {
	for _, orders := range []collector.TrafficBucket{
		{Requests: 100, Errors: 60}, // traffic normal, 60% failing
		{Requests: 9, Errors: 9},    // traffic collapsed, all failing
	} {
		t.Run(fmt.Sprintf("orders %d of %d failing", orders.Errors, orders.Requests), func(t *testing.T) {
			surgeHidesOrders(t, orders)
		})
	}
}

func surgeHidesOrders(t *testing.T, orders collector.TrafficBucket) {
	cfg := traffic.DefaultConfig()
	from := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	win := event.Window{From: from, To: from.Add(30 * time.Minute)}
	winB := map[string][]collector.TrafficBucket{}
	baseB := map[string][]collector.TrafficBucket{}
	for ts := win.From; ts.Before(win.To); ts = ts.Add(cfg.BucketSize) {
		winB["web"] = append(winB["web"], collector.TrafficBucket{Start: ts, Requests: 600, Errors: 6})
		winB["orders"] = append(winB["orders"], collector.TrafficBucket{Start: ts, Requests: orders.Requests, Errors: orders.Errors})
	}
	for ts := win.From.Add(-8 * 24 * time.Hour); ts.Before(win.From); ts = ts.Add(cfg.BucketSize) {
		baseB["web"] = append(baseB["web"], collector.TrafficBucket{Start: ts, Requests: 100, Errors: 1})
		baseB["orders"] = append(baseB["orders"], collector.TrafficBucket{Start: ts, Requests: 100, Errors: 1})
	}
	tr, perService := analyzeTraffic(winB, baseB, cfg, time.Time{})

	groups := []fingerprint.Group{{Class: fingerprint.ClassCode, Service: "orders",
		Signature: "nil pointer in checkout", Count: 50, First: from.Add(time.Minute)}}
	rep := fingerprint.Report{Total: 50, Groups: groups, Shares: map[fingerprint.Class]float64{fingerprint.ClassCode: 1}}
	deploy := event.Event{Kind: event.KindChange, Source: "github", ID: "d1", Service: "orders",
		Title: "deploy orders", Time: from.Add(-2 * time.Minute), Attrs: map[string]string{"change_type": "deploy"}}
	cands := rankChanges([]event.Event{deploy}, startOf([]event.Event{deploy}, rep, win), time.Hour)

	v := verdict.Decide(verdict.Input{
		Errors:         rep,
		Candidates:     cands,
		Traffic:        tr,
		ServiceTraffic: perService,
		BaselineErrors: map[fingerprint.Class]int{fingerprint.ClassCode: 20},
	}, verdict.DefaultConfig())
	if v.Side != verdict.SideOurSide {
		t.Fatalf("orders deploy + 60%% 5xx on orders gave %s (%s): %v", v.Label(), v.Confidence, v.Evidence)
	}
}
