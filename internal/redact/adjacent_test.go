package redact

import (
	"fmt"
	"testing"
)

// TestAdjacentNumbers: a phone number and a card number with only a space or
// a dash between them are both redacted whole. The digits of one must not be
// read as part of the other, which would leave the rest of a card visible.
func TestAdjacentNumbers(t *testing.T) {
	r := New()
	tests := []struct{ name, in, want string }{
		{"US phone then card", "+14155550100 4111 1111 1111 1111", "[phone] [card]"},
		{"grouped US phone then card", "+1 415 555 0100 4111 1111 1111 1111", "[phone] [card]"},
		{"dashed phone then dashed card", "+1-415-555-0100 4111-1111-1111-1111", "[phone] [card]"},
		{"dash between them", "+14155550100-4111-1111-1111-1111", "[phone]-[card]"},
		{"8-digit phone then card", "+29012345 4111 1111 1111 1111", "[phone] [card]"},
		{"phone then ungrouped card", "+14155550100 4111111111111111", "[phone] [card]"},
		{"phone then 4-6-5 card", "+14155550100 3782 822463 10005", "[phone] [card]"},
		{"phone then two cards", "+14155550100 5555 5555 5555 4444 5555 5555 5555 4444", "[phone] [card] [card]"},
		{"card then phone", "4111 1111 1111 1111 +14155550100", "[card] [phone]"},
		{"comma between them", "+14155550100, 4111 1111 1111 1111", "[phone], [card]"},
		{"phone then local phone", "+29012345 024 412 3456", "[phone] [phone]"},

		// 4444 5555 5555 5555 passes the Luhn check too.
		{"international phone whose end could start a card", "+233 24 123 4444 5555 5555 5555 4444", "[phone] [card]"},
		{"local phone whose end could start a card", "024 123 4444 5555 5555 5555 4444", "[phone] [card]"},
		{"local phone then card", "0244123456 4111 1111 1111 1111", "[phone] [card]"},
		{"two cards", "4111 1111 1111 1111 4111 1111 1111 1111", "[card] [card]"},

		// Area code in brackets.
		{"bracketed then card", "(024) 123 4567 4111 1111 1111 1111", "[phone] [card]"},
		{"bracketed US then card", "+1 (415) 555-0100 4111 1111 1111 1111", "[phone] [card]"},
		{"bracketed trunk zero then card", "(0)20 7946 0958 4111 1111 1111 1111", "[phone] [card]"},
		{"two bracketed then card", "(024) 123 4567 (024) 123 4567 4111 1111 1111 1111", "[phone] [phone] [card]"},
		{"short brackets then card", "(0) 20 4111 1111 1111 1111", "(0) 20 [card]"},

		// 067 4074 2026 and 0416 2500 500 look like phone numbers too, but
		// must not win over the one that starts before them.
		{"local phone then date", "sms to 024 067 4074 2026-12-22 failed", "sms to [phone] 2026-12-22 failed"},
		{"local phone then amounts", "call 024 976 0416 2500 500", "call [phone] 2500 500"},
		// 0958 500 4111 looks like one as well, and must not hide the card.
		{"bracketed, a number, then card", "+44 (0)20 7946 0958 500 4111 1111 1111 1111", "[phone] 500 [card]"},

		// What follows makes these too long to be one phone number.
		{"bracketed trunk zero then number", "call +44 (0)20 7946 0958 500 ms", "call [phone] 500 ms"},
		{"bracketed local then date", "(024) 123 4567 2026-12-22 failed", "[phone] 2026-12-22 failed"},
		{"bracketed local then amounts", "(024) 123 4567 2500 500", "[phone] 2500 500"},
		{"bracketed US local then date", "(415) 555-0100 2026-12-22", "[phone] 2026-12-22"},
		{"bracketed US then amounts", "+1 (415) 555-0100 2500 500 500", "[phone] 2500 500 500"},
		{"bracketed US then date", "+1 (415) 555-0100 2026-12-22", "[phone] 2026-12-22"},
		{"bracketed trunk zero then date", "+44 (0)20 7946 0958 2026-12-22", "[phone] 2026-12-22"},
		{"bracketed trunk zero then local phone", "(0)20 7946 0958 0244 123456", "[phone] [phone]"},
		{"bracketed, no known shape", "call (20) 7946 0958 now", "call [phone] now"},
		{"bracketed, then phone, then card", "(025)059 3032 025 096 6204 402 3750 078049 55013", "[phone] [phone] 402 [card]"},
		{"bracketed local, a later phone inside", "(024) 067 4074 2026-12-22", "[phone] 2026-12-22"},
		{"country code and brackets before a card", "+1 (0) 4111 1111 1111 1111", "+1 (0) [card]"},

		// 7736 2037 3964 500 402 and 7875 2500 2026 pass the Luhn check with
		// the group before them, but a real number starts earlier.
		{"card then amounts", "402 4702 7736 2037 3964 500 402", "402 [card] 500 402"},
		{"card then status and date", "4997 3605 3887 6926 402 2026-12-22", "[card] 402 2026-12-22"},
		{"international phone then amount and date", "+44 20 5631 7875 2500 2026-12-22", "[phone] 2500 2026-12-22"},

		// 4060 3782 822463 10005 passes the Luhn check too, so both readings
		// cover every digit: the longer phone number wins.
		{"tie, longest phone", "+1 415 555-4060 3782 822463 10005", "[phone] [card]"},
		// The same 19 digits cover more in cards, but fewer in all.
		{"local phone then card, a longer card inside", "024 123 4060 3782 822463 10005", "[phone] [card]"},
		{"tie, longest bracketed phone", "(0244) 123-4060 3782 822463 10005", "[phone] [card]"},
		{"groups that are no phone, then card", "upstream (503) 1234 5678 9012 3456 4111 1111 1111 1111", "upstream (503) 1234 5678 9012 3456 [card]"},

		// Unchanged: no card or phone number follows.
		{"spaced phone", "+1 415 555 0100", "[phone]"},
		{"phone then a number that is no card", "+1 415 555 0100 2026", "[phone]"},
		{"status then groups that are no card", "upstream (503) 1234 5678 9012 3456", "upstream (503) 1234 5678 9012 3456"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.String(tt.in)
			if got != tt.want {
				t.Errorf("String(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
			if again := r.String(got); again != got {
				t.Errorf("not idempotent: %q then %q", got, again)
			}
		})
	}
}

// TestPhoneThenCardForms puts every phone form before every card form.
func TestPhoneThenCardForms(t *testing.T) {
	r := New()
	phones := []string{
		"+29012345", "+14155550100", "+1 415 555 0100", "+1-415-555-0100", "+44 20 7946 0958",
		"+233 24 123 4567", "+233244123456", "024 123 4567", "0244123456", "0803 123 4567",
		"(024) 123 4567", "+1 (415) 555-0100", "+44 (0)20 7946 0958", "233241234567", "00233241234567",
	}
	cards := []string{
		"4111 1111 1111 1111", "4111-1111-1111-1111", "4111111111111111", "5555 5555 5555 4444",
		"3782 822463 10005", "378282246310005", "4222222222222", "6250 9410 0652 8599 016",
	}
	for _, p := range phones {
		for _, c := range cards {
			for _, sep := range []string{" ", ", "} {
				in := p + sep + c
				if got, want := r.String(in), fmt.Sprintf("[phone]%s[card]", sep); got != want {
					t.Errorf("String(%q) = %q, want %q", in, got, want)
				}
			}
		}
	}
}
