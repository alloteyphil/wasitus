package fingerprint

import "testing"

// TestMaybeProvider: Report.MaybeProvider counts the code samples that a
// known third-party host would have made a provider's failure (ADR-0024).
func TestMaybeProvider(t *testing.T) {
	const userRule = `
- id: acme-down
  class: dependency
  match:
    any:
      - {third_party: true, message_contains: "acme said no"}
- id: our-timeout
  class: code
  match:
    any:
      - {third_party: true, message_contains: "queue timed out"}
`
	rs, err := LoadRules([]byte(userRule), Options{InternalHosts: []string{"wallet-service"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		samples []Sample
		want    int
	}{
		{"no samples", nil, 0},
		{"a panic is ours", []Sample{{Message: "runtime error: index out of range [3]"}}, 0},
		{"a plain failure is ours", []Sample{{HTTPStatus: 500, Message: "could not save the order"}}, 0},
		{"a bare status says nothing", []Sample{{HTTPStatus: 503, Message: "HTTP 503"}}, 0},
		{"a timeout with no host", []Sample{{Message: "charge: context deadline exceeded"}}, 1},
		{"a refused connection with no host", []Sample{{Message: "dial tcp: connection refused"}}, 1},
		{"a timeout calling our host", []Sample{{Message: `Get "http://wallet-service:8080": context deadline exceeded`}}, 0},
		{"a timeout calling a provider is not code", []Sample{{Message: `Get "https://api.acme.com": context deadline exceeded`}}, 0},
		{"uncorroborated words", []Sample{{Message: "HTTP 503 ServiceUnavailable"}}, 1},
		{"an uncorroborated status", []Sample{{HTTPStatus: 429, Message: "HTTP 429"}}, 1},
		{"corroborated words are not code", []Sample{
			{Message: "HTTP 503 ServiceUnavailable"},
			{Outbound: true, ServerAddress: "api.acme.com", HTTPStatus: 503, Message: "HTTP 503"},
		}, 0},
		{"a user rule for a third party", []Sample{{Message: "acme said no"}}, 1},
		{"a user rule that says code", []Sample{{Message: "queue timed out"}}, 0},
		{"each sample counts once", []Sample{
			{Message: "charge: context deadline exceeded"},
			{Message: "charge: context deadline exceeded"},
			{Message: "runtime error: nil map"},
		}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rep := rs.Group(tt.samples)
			perGroup := 0
			for _, g := range rep.Groups {
				perGroup += g.MaybeProvider
			}
			if got := rep.MaybeProvider; got != tt.want || perGroup != got {
				t.Errorf("MaybeProvider = %d (%d over the groups), want %d", got, perGroup, tt.want)
			}
		})
	}
}
