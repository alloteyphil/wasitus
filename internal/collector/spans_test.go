package collector

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/event"
)

// spanFake is a fake that marks its events as spans.
type spanFake struct{ fake }

func (spanFake) EventsAreSpans() {}

// Run used to drop every event that began before the window, so a provider
// incident still open when the window started never reached the timeline
// (found by the 1 Dec 2026 bug hunt).
func TestRunKeepsOverlappingSpans(t *testing.T) {
	at := func(m int) *time.Time { v := start.Add(time.Duration(m) * time.Minute); return &v }
	span := func(id string, from int, end *time.Time) event.Event {
		e := ev(id, from, event.KindExternal, "status-page")
		e.End = end
		return e
	}
	events := []event.Event{
		span("open-before", -180, nil),     // still open: overlaps
		span("ends-inside", -30, at(10)),   // resolved inside: overlaps
		span("ends-at-start", -30, at(0)),  // touches the start: overlaps
		span("ended-before", -30, at(-1)),  // over before the window
		span("inside", 5, nil),             // starts inside
		span("after", 61, nil),             // starts after the window
		span("spans-window", -10, at(120)), // covers the whole window
	}
	want := []string{"open-before", "ends-at-start", "ends-inside", "spans-window", "inside"}

	got := Run(context.Background(), win, []Collector{spanFake{fake{name: "status-page", events: events}}})
	if !slices.Equal(ids(got.Events), want) {
		t.Errorf("span collector kept %v, want %v", ids(got.Events), want)
	}

	// A plain collector keeps only events that start inside the window.
	got = Run(context.Background(), win, []Collector{fake{name: "plain", events: events}})
	if !slices.Equal(ids(got.Events), []string{"inside"}) {
		t.Errorf("plain collector kept %v, want [inside]", ids(got.Events))
	}
}
