package expiry

import "testing"

// FuzzParseRDAP checks that any RDAP answer is parsed or refused, never a
// panic, and that a date returned is a real one.
func FuzzParseRDAP(f *testing.F) {
	for _, seed := range []string{
		`{"events":[{"eventAction":"expiration","eventDate":"2026-12-01T10:30:00Z"}]}`,
		`{"events":[{"eventAction":"registration","eventDate":"2020-01-01T00:00:00Z"}]}`,
		`{"events":[{"eventAction":"expiration","eventDate":"not a date"}]}`,
		`{"events":null}`, `[]`, `{`, ``,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		d, err := parseRDAP(body)
		if err == nil && d.IsZero() {
			t.Fatalf("parseRDAP(%q) returned a zero date without an error", body)
		}
	})
}
