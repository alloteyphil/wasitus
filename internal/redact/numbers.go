package redact

import "strings"

// A digit run is a sequence of digit groups joined by single separators
// (space, '-' or '.'), optionally after a '+': "+233 24 123 4567",
// "2026-11-14 03", "192.168.68.57". redactNumbers finds the runs that stand
// on their own and then looks inside each one for an international phone
// number at the start, card numbers, and local phone numbers. Working on whole
// groups keeps dates, IPs and versions intact.

// span is a half-open byte range of s.
type span struct{ start, end int }

// claim is a span of a run to replace with placeholder.
type claim struct {
	span
	placeholder string
}

// run is one digit run: its groups and whether it starts with '+'.
type run struct {
	s      string
	plus   bool
	groups []span
}

func redactNumbers(s string) string {
	var b strings.Builder
	last, i := 0, 0
	for i < len(s) {
		c := s[i]
		startsRun := isDigit(c) || (c == '+' && i+1 < len(s) && isDigit(s[i+1]))
		if !startsRun {
			if isWordByte(c) {
				i = skipWord(s, i) // letters glued to digits: ord_000123, v1, 4bf92f...
			} else {
				i++
			}
			continue
		}
		if gluedBefore(s, i) {
			// Part of a word or a decimal: 1.5, x.0244123456, ord-000123.
			i = skipWord(s, i+1)
			continue
		}
		r, end := scanRun(s, i)
		i = end
		claims, _ := r.claims()
		for _, cl := range claims {
			b.WriteString(s[last:cl.start])
			b.WriteString(cl.placeholder)
			last = cl.end
		}
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// gluedBefore reports whether the run starting at i is attached to what
// comes before it: a word character, a decimal point, or a '-' after a word
// character (an ID such as ord-000123).
func gluedBefore(s string, i int) bool {
	if i == 0 {
		return false
	}
	switch p := s[i-1]; {
	case isWordByte(p) || p == '.':
		return true
	case p == '-':
		return i >= 2 && isWordByte(s[i-2])
	}
	return false
}

// scanRun reads the digit run starting at i and returns it with the index
// just after it. A last group glued to a following word (1005ms, 30s) is not
// part of the run.
func scanRun(s string, i int) (run, int) {
	r := run{s: s, plus: s[i] == '+'}
	j := i
	if r.plus {
		j++
	}
	for {
		k := j
		for k < len(s) && isDigit(s[k]) {
			k++
		}
		r.groups = append(r.groups, span{j, k})
		if k+1 < len(s) && isSeparator(s[k]) && isDigit(s[k+1]) {
			j = k + 1
			continue
		}
		if k < len(s) && isWordByte(s[k]) {
			r.groups = r.groups[:len(r.groups)-1]
		}
		return r, k
	}
}

// claims returns what to replace in the run, in order, and how many digits
// that covers. Numbers next to each other can be read in several ways: in
// "+14155550100 4111 1111 1111 1111" the phone number could take the card's
// first group, which would leave the other twelve digits visible.
//
// A number that starts at a group is read the way that covers the most digits
// of the run from there on, the longest one between equals. It is not dropped
// for a number that starts later, even one that would cover more digits: in
// "024 067 4074 2026-12-22" the groups 067 4074 2026 look like a phone number
// too, and a card's last groups and an amount may pass the Luhn check. The one
// exception is a local phone number that hides part of a card, as 0958 500 4111
// does in "0958 500 4111 1111 1111 1111".
func (r run) claims() ([]claim, int) {
	n := len(r.groups)
	// For the groups from g on: the digits covered, how many of them are in
	// cards, the claim at g (no placeholder when g stays) and the group to go
	// on from.
	covered := make([]int, n+1)
	cards := make([]int, n+1)
	best := make([]claim, n)
	next := make([]int, n)
	for i := n - 1; i >= 0; i-- {
		found := false
		try := func(placeholder string, minDigits, maxDigits int, ok func(i, j int) bool) {
			for j, digits := r.window(i, maxDigits); j >= i && digits >= minDigits; j-- {
				if c := digits + covered[j+1]; (!found || c > covered[i]) && ok(i, j) {
					found = true
					covered[i], cards[i], next[i] = c, cards[j+1], j+1
					if placeholder == card {
						cards[i] += digits
					}
					best[i] = claim{span{r.groups[i].start, r.groups[j].end}, placeholder}
				}
				digits -= r.len(j)
			}
		}
		if i == 0 && r.plus {
			// E.164 allows at most 15 digits.
			try(phone, 7, 15, func(int, int) bool { return true })
			best[0].start-- // the '+'
		}
		try(card, 13, 19, r.isCard)
		local := !found // a card or an international number is never dropped
		try(phone, 10, 11, r.isLocalPhone)
		hidesCard := covered[i+1] > covered[i] && cards[i+1] > cards[i]
		if !found || (local && hidesCard) {
			covered[i], cards[i], next[i], best[i] = covered[i+1], cards[i+1], i+1, claim{}
		}
	}
	var out []claim
	for g := 0; g < n; g = next[g] {
		if best[g].placeholder != "" {
			out = append(out, best[g])
		}
	}
	return out, covered[0]
}

// window returns the last group of the longest window of groups from i on
// that holds at most maxDigits digits, and its digits; i-1 when there is none.
func (r run) window(i, maxDigits int) (last, digits int) {
	last = i - 1
	for last+1 < len(r.groups) && digits+r.len(last+1) <= maxDigits {
		last++
		digits += r.len(last)
	}
	return last, digits
}

// isCard reports whether groups i..j look like a payment card number:
// 13 to 19 digits that pass the Luhn check, starting with 2 to 9, either
// ungrouped or grouped as 4 digits then groups of 3 to 6 (4-4-4-4, 4-6-5),
// joined by spaces or dashes, not part of a decimal and not after a '+'.
func (r run) isCard(i, j int) bool {
	if (i == 0 && r.plus) || r.dotBefore(i) || r.dotAfter(j) {
		return false
	}
	if j > i && r.len(i) != 4 {
		return false
	}
	for g := i + 1; g <= j; g++ {
		if r.s[r.groups[g].start-1] == '.' || r.len(g) < 3 || r.len(g) > 6 {
			return false
		}
	}
	digits := r.digits(i, j)
	return len(digits) >= 13 && digits[0] >= '2' && luhn(digits)
}

// isLocalPhone reports whether groups i..j look like a phone number in
// national format: a trunk 0 then a non-zero digit, 10 or 11 digits in all,
// either ungrouped or in up to 4 groups of which the first has at least 3
// digits and the others at least 2, and not part of a decimal.
func (r run) isLocalPhone(i, j int) bool {
	if r.dotBefore(i) || r.dotAfter(j) || j-i >= 4 {
		return false
	}
	first := r.s[r.groups[i].start:r.groups[i].end]
	if len(first) < 3 || first[0] != '0' || first[1] == '0' {
		return false
	}
	for g := i + 1; g <= j; g++ {
		if r.len(g) < 2 {
			return false
		}
	}
	n := len(r.digits(i, j))
	return n == 10 || n == 11
}

func (r run) len(g int) int { return r.groups[g].end - r.groups[g].start }

// dotBefore reports whether group g follows a '.' separator, as the
// fraction of a decimal number does.
func (r run) dotBefore(g int) bool {
	return g > 0 && r.s[r.groups[g].start-1] == '.'
}

// dotAfter reports whether a '.' separator follows group g.
func (r run) dotAfter(g int) bool {
	return g < len(r.groups)-1 && r.s[r.groups[g].end] == '.'
}

// digits returns the digits of groups i..j without separators.
func (r run) digits(i, j int) string {
	var b strings.Builder
	for g := i; g <= j; g++ {
		b.WriteString(r.s[r.groups[g].start:r.groups[g].end])
	}
	return b.String()
}

// luhn reports whether the decimal digits pass the Luhn checksum.
func luhn(digits string) bool {
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isSeparator(c byte) bool { return c == ' ' || c == '-' || c == '.' }

func isWordByte(c byte) bool {
	return isDigit(c) || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func skipWord(s string, i int) int {
	for i < len(s) && isWordByte(s[i]) {
		i++
	}
	return i
}
