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
		{"a bare status from a provider's URL", []Sample{{Message: `Post "https://api.acme.com/v1/charges": HTTP 503`}}, 1},
		{"a status and its words from a provider's URL", []Sample{{Message: `Post "https://api.acme.com/v1/charges": 502 Bad Gateway`}}, 1},
		{"a status and its words with no host", []Sample{{Message: "charge failed: 502 Bad Gateway"}}, 0},
		{"a bare status with a peer", []Sample{{Message: "charge failed: status code: 500", Peer: "Acme Payments"}}, 1},
		{"a bare status from our host", []Sample{{Message: `Get "http://wallet-service:8080": HTTP 503`}}, 0},
		{"a bare status with our peer", []Sample{{Message: "charge failed: HTTP 503", Peer: "wallet-service"}}, 0},
		{"a provider that rejected our request", []Sample{{Message: "HTTP 502: charge rejected: HTTP 400", Peer: "api.acme.com"}}, 0},
		{"only the status we answered with", []Sample{{HTTPStatus: 502, Message: "could not save the order", Peer: "api.acme.com"}}, 0},
		{"the words of a 503 with no host", []Sample{{Message: "HTTP 503 Service Unavailable"}}, 1},
		{"the words of a 503 from a provider's URL", []Sample{
			{Message: "503 Server Error: Service Unavailable for url: https://api.acme.com/v1/charges"}}, 1},
		{"the words of a 503 and no number", []Sample{{Message: "charge failed: Service Unavailable"}}, 1},
		{"the words of a 503 from our host", []Sample{{Message: `Get "http://wallet-service:8080": 503 Service Unavailable`}}, 0},
		{"our 503 around a rejected request", []Sample{{Message: "HTTP 503 Service Unavailable: charge rejected: HTTP 400"}}, 0},
		{"our 503 around a request a peer rejected", []Sample{{Message: "HTTP 503 Service Unavailable: charge rejected: HTTP 400", Peer: "api.acme.com"}}, 0},
		{"our 503 around a URL that rejected the request", []Sample{
			{Message: `503 Service Unavailable: Post "https://api.acme.com/v1/charges": 400 Bad Request`}}, 0},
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

// TestLastMessageStatus: the last status in a message is the innermost call's.
func TestLastMessageStatus(t *testing.T) {
	for msg, want := range map[string]int{
		"":                             0,
		"could not save 503 orders":    0,
		"HTTP 503":                     503,
		"http/1.1 502 Bad Gateway":     502,
		"HTTP 5030":                    0,
		"unexpected status 504":        504,
		"status code: 500":             500,
		"StatusCode=503, RequestID: 1": 503,
		`{"status":503}`:               503,
		`{\"status_code\": 503}`:       503,
		"500 Server Error: for url: https://api.acme.com":                        500,
		"HTTP 502: charge rejected: HTTP 400":                                    400,
		"charge failed: 504 Gateway Timeout":                                     504,
		"500 internal server error":                                              500,
		"502 Bad Gateway: charge rejected: 400 Bad Request":                      400,
		"HTTP Error 502: Bad Gateway":                                            502,
		"Server returned HTTP response code: 503 for URL: https://api.acme.com/": 503,
		"Response code 502 (Bad Gateway)":                                        502,
		"Response{protocol=h2, code=503, message=, url=https://api.acme.com/}":   503,
		"https://api.acme.com/v1/charges returned 503":                           503,
		"returned 200 rows":                                                      0,
		"exit code=503":                                                          0,
		"502 orders failed":                                                      0,
		"http://api.acme.com:500/x":                                              0,
	} {
		if got := lastMessageStatus(msg); got != want {
			t.Errorf("lastMessageStatus(%q) = %d, want %d", msg, got, want)
		}
	}
}
