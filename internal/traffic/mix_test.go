package traffic

import (
	"math"
	"testing"
)

func TestErrorMixStable(t *testing.T) {
	usual := map[string]int{"dependency": 40, "code": 10} // mockpay hiccups and a few bugs

	tests := []struct {
		name             string
		baseline, window map[string]int
		tolerance        float64
		want             bool
	}{
		{"same mix, ten times the errors (S6)", usual, map[string]int{"dependency": 400, "code": 100}, 0.15, true},
		{"429s appear (S4)", usual, map[string]int{"dependency": 40, "code": 10, "limit": 450}, 0.15, false},
		{"small drift", map[string]int{"code": 50, "dependency": 50}, map[string]int{"code": 60, "dependency": 40}, 0.15, true},
		{"change of exactly the tolerance", map[string]int{"code": 50, "dependency": 50}, map[string]int{"code": 65, "dependency": 35}, 0.15, true},
		{"change just over the tolerance", map[string]int{"code": 50, "dependency": 50}, map[string]int{"code": 66, "dependency": 34}, 0.15, false},
		{"a class disappears", map[string]int{"code": 50, "dependency": 50}, map[string]int{"code": 100}, 0.15, false},
		{"a small new class within tolerance", map[string]int{"code": 100}, map[string]int{"code": 90, "expiry": 10}, 0.15, true},
		{"zero tolerance, same mix", usual, map[string]int{"dependency": 4, "code": 1}, 0, true},
		{"zero tolerance, any change", usual, map[string]int{"dependency": 41, "code": 10}, 0, false},
		{"tolerance of 1 accepts any two mixes", map[string]int{"code": 1}, map[string]int{"limit": 1}, 1, true},

		{"no errors at all", nil, nil, 0.15, true},
		{"empty maps", map[string]int{}, map[string]int{}, 0.15, true},
		{"errors stop in the window", usual, nil, 0.15, true},
		{"errors appear in the window", nil, map[string]int{"account": 3}, 0.15, false},
		{"zero and negative counts are ignored", map[string]int{"code": 10, "limit": 0}, map[string]int{"code": 5, "expiry": -3}, 0.15, true},
		{"only zero counts in the window", usual, map[string]int{"code": 0}, 0.15, true},
		{"only zero counts in the baseline", map[string]int{"code": 0}, map[string]int{"code": 3}, 0.15, false},

		{"negative tolerance", usual, usual, -0.1, false},
		{"NaN tolerance", usual, usual, math.NaN(), false},
		{"negative tolerance with no errors", nil, nil, -0.1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ErrorMixStable(tt.baseline, tt.window, tt.tolerance); got != tt.want {
				t.Errorf("ErrorMixStable(%v, %v, %v) = %v, want %v",
					tt.baseline, tt.window, tt.tolerance, got, tt.want)
			}
		})
	}
}

func TestErrorMixStableGrowth(t *testing.T) {
	// homepage-flood.r1 (bench pass 2): a 60-minute lookback and a 30-minute
	// window, so the window would hold half the lookback's errors.
	floodBase := map[string]int{"code": 688, "dependency": 366}
	usual := map[string]int{"dependency": 40, "code": 10}

	tests := []struct {
		name             string
		baseline, window map[string]int
		tolerance, scale float64
		want             bool
	}{
		{"share up 16 points, count below the baseline rate (homepage-flood.r1)", floodBase, map[string]int{"code": 13, "dependency": 3}, 0.15, 0.5, true},
		{"share up 16 points and count above the baseline rate", floodBase, map[string]int{"code": 650, "dependency": 150}, 0.15, 0.5, false},
		{"same mix, ten times the errors (S6)", usual, map[string]int{"dependency": 400, "code": 100}, 0.15, 1, true},
		{"429s appear (S4)", usual, map[string]int{"dependency": 40, "code": 10, "limit": 450}, 0.15, 1, false},
		{"a new class at a small share among baseline errors stays stable, as today", floodBase, map[string]int{"code": 12, "dependency": 3, "limit": 1}, 0.15, 0.5, true},
		{"a new class with no baseline errors", nil, map[string]int{"limit": 1}, 0.15, 0.5, false},
		{"a new class with no baseline errors, tolerance 1", nil, map[string]int{"limit": 1}, 1, 0.5, false},
		{"a class disappears and the other stays under its rate", map[string]int{"code": 50, "dependency": 50}, map[string]int{"code": 40}, 0.15, 1, true},
		{"a class disappears and the other rises above its rate", map[string]int{"code": 50, "dependency": 50}, map[string]int{"code": 100}, 0.15, 1, false},
		// An earlier fault in the lookback hides a new rise of the same class
		// (ADR-0019 risk; option K would change this).
		{"an earlier fault in the lookback hides a rise of its class", map[string]int{"code": 633, "dependency": 174}, map[string]int{"code": 230, "dependency": 18}, 0.15, 0.5, true},
		{"count of exactly the baseline rate", map[string]int{"code": 10, "dependency": 90}, map[string]int{"code": 5, "dependency": 5}, 0.15, 0.5, true},

		{"no errors at all", nil, nil, 0.15, 0.5, true},
		{"errors stop in the window", usual, nil, 0.15, 0.5, true},
		{"zero and negative counts are ignored", map[string]int{"code": 10, "limit": 0}, map[string]int{"code": 5, "expiry": -3}, 0.15, 0.5, true},

		{"negative tolerance", usual, usual, -0.1, 1, false},
		{"NaN tolerance", usual, usual, math.NaN(), 1, false},
		{"zero scale", usual, usual, 0.15, 0, false},
		{"negative scale", usual, usual, 0.15, -1, false},
		{"NaN scale", usual, usual, 0.15, math.NaN(), false},
		{"infinite scale", usual, usual, 0.15, math.Inf(1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ErrorMixStableGrowth(tt.baseline, tt.window, tt.tolerance, tt.scale); got != tt.want {
				t.Errorf("ErrorMixStableGrowth(%v, %v, %v, %v) = %v, want %v",
					tt.baseline, tt.window, tt.tolerance, tt.scale, got, tt.want)
			}
		})
	}
}

// FuzzErrorMixStableGrowth checks that the growth rule never panics and is
// never stricter than ErrorMixStable (ADR-0019): whenever the shares-only
// check passes, the growth check passes too, for any valid scale.
func FuzzErrorMixStableGrowth(f *testing.F) {
	f.Add(688, 366, 0, 13, 3, 0, 0.15, 0.5)
	f.Add(40, 10, 0, 40, 10, 450, 0.15, 1.0)
	f.Add(0, 0, 0, 0, 0, 1, 0.15, 0.5)
	f.Add(50, 50, 0, 100, 0, 0, 0.15, 1.0)
	f.Add(633, 174, 0, 230, 18, 0, 0.15, 0.5)
	f.Add(1, 0, 0, 0, 1, 0, 1.0, 2.0)
	f.Fuzz(func(t *testing.T, b1, b2, b3, w1, w2, w3 int, tolerance, scale float64) {
		base := map[string]int{"code": b1, "dependency": b2, "limit": b3}
		win := map[string]int{"code": w1, "dependency": w2, "limit": w3}
		growth := ErrorMixStableGrowth(base, win, tolerance, scale)
		validScale := !math.IsNaN(scale) && !math.IsInf(scale, 0) && scale > 0
		if validScale && ErrorMixStable(base, win, tolerance) && !growth {
			t.Errorf("stricter than ErrorMixStable: base %v, window %v, tolerance %v, scale %v", base, win, tolerance, scale)
		}
		if !validScale && growth {
			t.Errorf("invalid scale %v passed", scale)
		}
	})
}
