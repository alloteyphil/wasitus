package verdict

import (
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
	"github.com/alloteyphil/wasitus/internal/event"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
)

// ADR-0016 rule 7: a change that is a candidate only because the start moved
// later is at most medium, and the evidence says how the start was set.
func TestStartInfo(t *testing.T) {
	rs := labRules(t)
	cfg := DefaultConfig()
	code := fingerprint.Sample{Time: t0, Service: "orders-service", HTTPStatus: 500, ExceptionType: "runtime.boundsError",
		Message: "runtime error: index out of range [3] with length 3"}
	dep := deployEvent("dep-1", "orders-service", "Deployed orders-service v1.4.0", t0.Add(-time.Minute))
	in := func(start StartInfo) Input {
		return Input{
			Errors:     rs.Group(repeatSamples(20, code)),
			Candidates: correlate.Rank(correlate.Symptom{Start: t0, Service: "orders-service"}, []event.Event{dep}, correlate.DefaultWeights()),
			Start:      start,
		}
	}
	moved := StartInfo{At: t0, Moved: true, OngoingGroups: 2, MovedChanges: []ChangeRef{{Source: "github", ID: "dep-1"}}}

	tests := []struct {
		name     string
		start    StartInfo
		wantConf Confidence
		want     []string
		notWant  []string
	}{
		{
			name: "start not moved", start: StartInfo{At: t0}, wantConf: ConfidenceHigh,
			notWant: []string{"already happening", "not fired alerts", "at most medium"},
		},
		{
			name: "moved-start change capped", start: moved, wantConf: ConfidenceMedium,
			want: []string{
				`change "Deployed orders-service v1.4.0" is a candidate only because the incident start moved later`,
				"2 error group(s) were already happening through the lookback and do not set the incident start (start used: 2026-11-26 09:00 UTC)",
			},
		},
		{
			name: "moved, another change", wantConf: ConfidenceHigh,
			start: StartInfo{At: t0, Moved: true, OngoingGroups: 1, MovedChanges: []ChangeRef{{Source: "github", ID: "other"}}},
			want:  []string{"1 error group(s) were already happening"}, notWant: []string{"at most medium"},
		},
		{
			name: "moved by a group that rose", wantConf: ConfidenceHigh,
			start:   StartInfo{At: t0, Moved: true, RisingGroups: 1, IgnoredSymptoms: 2},
			want:    []string{"1 error group(s) were already happening through the lookback and set the incident start only where they more than doubled"},
			notWant: []string{"not fired alerts"},
		},
		{
			name: "moved by rule 0 only", wantConf: ConfidenceHigh,
			start: StartInfo{At: t0, Moved: true, IgnoredSymptoms: 3},
			want:  []string{"3 symptom event(s) that are not fired alerts (resolved or no-data alerts, error summaries) were not used as the incident start"},
		},
		{
			name: "ignored symptoms that did not move it", wantConf: ConfidenceHigh,
			start: StartInfo{At: t0, IgnoredSymptoms: 3}, notWant: []string{"not fired alerts"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(in(tt.start), cfg)
			if got.Side != SideOurSide || got.Confidence != tt.wantConf {
				t.Fatalf("got %s %s, want OUR_SIDE / change %s", got.Label(), got.Confidence, tt.wantConf)
			}
			joined := strings.Join(got.Evidence, "\n")
			for _, w := range tt.want {
				if !strings.Contains(joined, w) {
					t.Errorf("evidence lacks %q:\n%s", w, joined)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(joined, w) {
					t.Errorf("evidence has %q:\n%s", w, joined)
				}
			}
		})
	}
}
