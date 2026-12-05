package traffic

import "math"

// mixEpsilon absorbs float rounding, so that a share change of exactly the
// tolerance (0.5 to 0.35 with a tolerance of 0.15) counts as within it.
const mixEpsilon = 1e-9

// ErrorMixStable reports whether window has the same kinds of error as
// baseline: for every class in either map, its share of all errors changes by
// at most tolerance. Counts are errors per class. Classes are plain strings
// (the fingerprint cause classes, such as "code" or "limit") so that this
// package does not depend on the fingerprint package.
//
// Only the mix matters, not the volume: ten times the errors in the same
// proportions is stable. Counts of zero or less are ignored. Empty inputs:
//
//   - No errors in window (whatever baseline has): true. Nothing new appeared,
//     so the errors cannot point at a cause other than the traffic.
//   - Errors in window but none in baseline: false. Every class is new.
//
// A negative or NaN tolerance is invalid and gives false, even for empty
// inputs. A tolerance of 1 or more accepts any two mixes that both have errors.
func ErrorMixStable(baseline, window map[string]int, tolerance float64) bool {
	if math.IsNaN(tolerance) || tolerance < 0 {
		return false
	}
	baseTotal, windowTotal := total(baseline), total(window)
	if windowTotal == 0 {
		return true
	}
	if baseTotal == 0 {
		return false
	}
	for _, counts := range []map[string]int{baseline, window} {
		for class := range counts {
			change := math.Abs(share(baseline[class], baseTotal) - share(window[class], windowTotal))
			if change > tolerance+mixEpsilon {
				return false
			}
		}
	}
	return true
}

// total adds up the positive counts in m.
func total(m map[string]int) int {
	t := 0
	for _, n := range m {
		if n > 0 {
			t = addSat(t, n)
		}
	}
	return t
}

// share is n's share of total, treating counts of zero or less as none.
func share(n, total int) float64 {
	if n <= 0 {
		return 0
	}
	return rate(n, total)
}

// ErrorMixStableGrowth is ErrorMixStable where a class changes the mix only
// if it rose (ADR-0019): its share grew by more than tolerance **and** its
// window count is above its baseline count times scale. scale is the
// window's length over the baseline's, so baseline × scale is what the
// window would hold at the baseline's rate.
//
// Per class it is as strict as ErrorMixStable for a class new in the
// window: with errors in the baseline, a new class (baseline count 0) fails
// only when its share is above tolerance, as there; with none, any window
// error fails, as there. As a whole it is more lenient, never stricter: a
// class whose share fell, or rose only because others fell while its count
// stayed at or below its baseline rate, no longer fails it. So whenever
// ErrorMixStable passes, this passes too, for any scale above 0.
//
// Empty inputs and an invalid tolerance give the same results as
// ErrorMixStable. A scale that is not a positive finite number is invalid
// and gives false.
func ErrorMixStableGrowth(baseline, window map[string]int, tolerance, scale float64) bool {
	if math.IsNaN(tolerance) || tolerance < 0 {
		return false
	}
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		return false
	}
	baseTotal, windowTotal := total(baseline), total(window)
	if windowTotal == 0 {
		return true
	}
	if baseTotal == 0 {
		return false
	}
	for class, n := range window {
		if n <= 0 {
			continue
		}
		rise := share(n, windowTotal) - share(baseline[class], baseTotal)
		if rise > tolerance+mixEpsilon && float64(n) > float64(max(baseline[class], 0))*scale {
			return false
		}
	}
	return true
}
