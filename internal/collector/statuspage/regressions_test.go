package statuspage

import (
	"context"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

// Regression tests for the 1 Dec 2026 bug hunt.

// An unresolved provider incident that began before window+lookback overlaps
// the window, so it must reach the timeline through collector.Run (ADR-0013).
func TestOngoingIncidentReachesTheTimeline(t *testing.T) {
	const body = `{"incidents":[{"id":"inc9","name":"Payments down","status":"identified","impact":"major",
	 "created_at":"2026-11-26T06:00:00Z","started_at":"2026-11-26T06:00:00Z","resolved_at":null,"components":[]}]}`
	srv := serve(t, 200, body)
	c, err := New([]Page{{Provider: "mockpay", URL: srv.URL}}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	win := event.Window{From: t0, To: t0.Add(30 * time.Minute)}.WithLookback(time.Hour) // 08:00-09:30
	res := collector.Run(context.Background(), win, []collector.Collector{c})
	if len(res.Events) != 1 || res.Events[0].End != nil {
		t.Fatalf("timeline has %d event(s), want the one open incident: %+v", len(res.Events), res.Events)
	}
}

func TestDecodeMaintenanceAndBadTimes(t *testing.T) {
	win := event.Window{From: t0, To: t0.Add(30 * time.Minute)} // 09:00-09:30
	tests := []struct {
		name      string
		incident  string
		wantKept  bool
		wantStart time.Time
		wantEnd   *time.Time // nil: still open
	}{
		{
			// Announced days before; not started, so no incident yet.
			name: "scheduled maintenance not started",
			incident: `{"id":"m1","name":"DB upgrade","status":"scheduled","impact":"maintenance",
			 "created_at":"2026-11-20T10:00:00Z","scheduled_for":"2026-11-26T09:10:00Z","resolved_at":null}`,
		},
		{
			// In progress: runs from scheduled_for, not from the announcement.
			name: "maintenance in progress",
			incident: `{"id":"m2","name":"DB upgrade","status":"in_progress","impact":"maintenance",
			 "created_at":"2026-11-20T10:00:00Z","scheduled_for":"2026-11-26T09:10:00Z","resolved_at":null}`,
			wantKept:  true,
			wantStart: t0.Add(10 * time.Minute),
		},
		{
			// Begun early: the real started_at wins over scheduled_for.
			name: "maintenance started before its schedule",
			incident: `{"id":"m4","name":"DB upgrade","status":"in_progress","impact":"maintenance",
			 "created_at":"2026-11-20T10:00:00Z","started_at":"2026-11-26T09:05:00Z",
			 "scheduled_for":"2026-11-26T10:00:00Z","resolved_at":null}`,
			wantKept:  true,
			wantStart: t0.Add(5 * time.Minute),
		},
		{
			// started_at equal to created_at is the announcement, not a start.
			name: "maintenance with started_at at announcement",
			incident: `{"id":"m5","name":"DB upgrade","status":"in_progress","impact":"maintenance",
			 "created_at":"2026-11-20T10:00:00Z","started_at":"2026-11-20T10:00:00Z",
			 "scheduled_for":"2026-11-26T09:10:00Z","resolved_at":null}`,
			wantKept:  true,
			wantStart: t0.Add(10 * time.Minute),
		},
		{
			// Announced long ago, but the work starts after the window.
			name: "maintenance in progress after the window",
			incident: `{"id":"m3","name":"DB upgrade","status":"in_progress","impact":"maintenance",
			 "created_at":"2026-11-20T10:00:00Z","scheduled_for":"2026-11-26T10:00:00Z","resolved_at":null}`,
		},
		{
			// resolved_at before the start: resolved, not open for ever.
			name: "resolved before it started",
			incident: `{"id":"i1","name":"Errors","status":"resolved","impact":"major",
			 "created_at":"2026-11-26T08:00:00Z","resolved_at":"2026-11-26T07:00:00Z"}`,
		},
		{
			name: "resolved before it started, inside the window",
			incident: `{"id":"i2","name":"Errors","status":"resolved","impact":"major",
			 "created_at":"2026-11-26T09:05:00Z","resolved_at":"2026-11-26T09:00:00Z"}`,
			wantKept:  true,
			wantStart: t0.Add(5 * time.Minute),
			wantEnd:   ptr(t0.Add(5 * time.Minute)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evs, _, _, err := decode([]byte(`{"incidents":[`+tt.incident+`]}`), Page{Provider: "mockpay"}, win)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.wantKept {
				if len(evs) != 0 {
					t.Fatalf("kept %+v, want nothing", evs)
				}
				return
			}
			if len(evs) != 1 {
				t.Fatalf("got %d events, want 1", len(evs))
			}
			e := evs[0]
			if !e.Time.Equal(tt.wantStart) {
				t.Errorf("start %v, want %v", e.Time, tt.wantStart)
			}
			switch {
			case tt.wantEnd == nil && e.End != nil:
				t.Errorf("end %v, want still open", *e.End)
			case tt.wantEnd != nil && (e.End == nil || !e.End.Equal(*tt.wantEnd)):
				t.Errorf("end %v, want %v", e.End, *tt.wantEnd)
			}
		})
	}
}

func ptr(t time.Time) *time.Time { return &t }
