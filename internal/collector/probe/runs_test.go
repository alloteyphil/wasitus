package probe

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)

// steps reads a string of F (failing), P (passing) and . (missing).
func steps(s string) []StepValue {
	out := make([]StepValue, len(s))
	for i, c := range s {
		switch c {
		case 'F':
			out[i] = StepFail
		case 'P':
			out[i] = StepPass
		}
	}
	return out
}

// describe writes runs as "start-end" minutes after t0, "start-" when open,
// with a leading "!" when already failing.
func describe(runs []Run) string {
	var parts []string
	for _, r := range runs {
		s := fmt.Sprint(int(r.Start.Sub(t0) / time.Minute))
		if r.AlreadyFailing {
			s = "!" + s
		}
		s += "-"
		if r.End != nil {
			s += fmt.Sprint(int(r.End.Sub(t0) / time.Minute))
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

func TestFindRuns(t *testing.T) {
	tests := []struct {
		name  string
		steps string
		rng   time.Duration
		runs  string
		blips int
	}{
		// One failed probe is seen by range/step = 2 steps: a blip.
		{"single failed probe is a blip", "PPFFPPP", 2 * time.Minute, "", 1},
		// Three failing steps: a run. It ends at the first passing step
		// (minute 5) moved back by range-step (1m).
		{"run with end pulled back", "PPFFFPP", 2 * time.Minute, "2-4", 0},
		{"longer range pulls back more", "PFFFFFFPP", 5 * time.Minute, "1-3", 0},
		{"longer range needs more failing steps", "PFFFFFPP", 5 * time.Minute, "", 1},
		{"already failing at the first step", "FFFPP", 2 * time.Minute, "!0-2", 0},
		// Review regression: the prober's first samples already fail, after
		// minutes with no data; the real start is just as unknown.
		{"already failing at the first sample", "..FFFPP", 2 * time.Minute, "!2-4", 0},
		{"a pass before the first failure gives a known start", "..PFFFP", 2 * time.Minute, "3-5", 0},
		{"still failing at the end has no end", "PPFFFF", 2 * time.Minute, "2-", 0},
		{"still failing across a short trailing gap", "PPFFF..", 2 * time.Minute, "2-", 0},
		{"gaps of up to 2 steps join a stretch", "PF.F..FP", 2 * time.Minute, "1-6", 0},
		// Ended by the gap: the step after the last failure stands in for
		// the passing step. The stretch after the gap may have been failing
		// all through it, so its start is unknown.
		{"a gap of 3 steps ends it", "PFFF...FFFP", 2 * time.Minute, "1-3 !7-9", 0},
		// Review regression (R1): a probe failing all along, split by a
		// scrape gap, must not seem to start failing after the gap.
		{"failing all along, split by a gap", "FFFF...FFFF", 2 * time.Minute, "!0-3 !7-", 0},
		{"a pass then a gap: start after the gap unknown", "PPP...FFFP", 2 * time.Minute, "!6-8", 0},
		{"a gap of 2 steps keeps the start known", "PP..FFFP", 2 * time.Minute, "4-6", 0},
		{"two blips split by a gap", "PFF...FFP", 2 * time.Minute, "", 2},
		{"a passing step ends a stretch", "FFPFFPFF", 2 * time.Minute, "", 3},
		{"no data", ".....", 2 * time.Minute, "", 0},
		{"all passing", "PPPPP", 2 * time.Minute, "", 0},
		{"range 1m: two failing steps are two probes", "PFFP", time.Minute, "1-3", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs, blips := FindRuns(steps(tt.steps), t0, tt.rng)
			if got := describe(runs); got != tt.runs || blips != tt.blips {
				t.Errorf("FindRuns(%s) = %q, %d blips; want %q, %d", tt.steps, got, blips, tt.runs, tt.blips)
			}
			for _, r := range runs {
				if r.End != nil && !r.End.After(r.Start) {
					t.Errorf("run ends at %v, not after its start %v", r.End, r.Start)
				}
			}
		})
	}
}

// FuzzFindRuns checks that any step sequence gives ordered runs that end
// after they start, never a panic.
func FuzzFindRuns(f *testing.F) {
	for _, s := range []string{"", "F", "PPFFFPP", "FF.F..FFF...F", "FPFPFPFP"} {
		f.Add(s, uint8(2))
	}
	f.Fuzz(func(t *testing.T, s string, minutes uint8) {
		rng := time.Duration(minutes%30+1) * time.Minute
		runs, blips := FindRuns(steps(s), t0, rng)
		if blips < 0 {
			t.Fatal("negative blips")
		}
		for i, r := range runs {
			if r.End != nil && !r.End.After(r.Start) {
				t.Fatalf("run %d ends at %v, not after %v", i, r.End, r.Start)
			}
			if i > 0 && (runs[i-1].End == nil || !r.Start.After(runs[i-1].Start)) {
				t.Fatalf("runs out of order: %v", describe(runs))
			}
		}
	})
}
