package fingerprint

import (
	_ "embed" // for the built-in rules
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Class is the kind of cause behind an error.
type Class string

// The cause classes a rule can give.
const (
	ClassCode       Class = "code"       // a fault in our own services
	ClassDependency Class = "dependency" // a third party failing: outage, timeout, unreachable
	ClassAccount    Class = "account"    // our account with a provider: suspended, unpaid, not enabled
	ClassLimit      Class = "limit"      // rate limits and quotas
	ClassExpiry     Class = "expiry"     // expired or unverifiable certificates, tokens and keys
)

// Valid reports whether c is one of the classes above.
func (c Class) Valid() bool {
	switch c {
	case ClassCode, ClassDependency, ClassAccount, ClassLimit, ClassExpiry:
		return true
	}
	return false
}

// Rule IDs that Classify reports when no rule matches. Rules may not use them.
const (
	FallbackOutbound = "fallback-outbound" // a call to a third party failed
	FallbackOurs     = "fallback-ours"     // an inbound request, or a call to our own service, failed
	// FallbackUncorroborated is the rule ID Group gives a sample whose rule
	// needs corroboration that no other sample gave (see the package comment).
	FallbackUncorroborated = "fallback-uncorroborated"
)

// RuleAccessDenied is the built-in rule for AccessDenied errors. They are
// account class, but usually follow a change to our own permissions, so the
// verdict treats them differently from a suspended account.
const RuleAccessDenied = "account-access-denied"

// Sample is one error seen in telemetry: an error span or an error log record.
type Sample struct {
	Time          time.Time         `json:"time"`
	Service       string            `json:"service"`                  // the service that reported the error
	Outbound      bool              `json:"outbound,omitempty"`       // a client span: Service called someone
	HTTPStatus    int               `json:"http_status,omitempty"`    // 0 when unknown
	ServerAddress string            `json:"server_address,omitempty"` // who Service called (outbound only)
	Peer          string            `json:"peer,omitempty"`           // who a log says it called; used only when nothing else names a host
	ExceptionType string            `json:"exception_type,omitempty"`
	Message       string            `json:"message,omitempty"`
	Attrs         map[string]string `json:"attrs,omitempty"`
}

// Options tune how samples are classified.
type Options struct {
	// InternalHosts are the host names of our own services, such as
	// "orders-service" or "localhost". A failed call to one of them is our
	// own problem, not a third party's. Matching ignores case and ports. An
	// entry that starts with a dot, such as ".svc.cluster.local", matches
	// that domain and every host under it. A cluster name whose first DNS
	// label is an exact entry ("orders-service.shop.svc.cluster.local" for
	// "orders-service") also matches, but a public name such as
	// "orders-service.example.com" does not; private, loopback and link-local
	// IP addresses always count as ours.
	InternalHosts []string
}

// RuleSet is an ordered list of rules and the options they run with. It is
// safe for concurrent use.
type RuleSet struct {
	rules    []rule
	internal hostSet
}

//go:embed rules.yaml
var builtinRules []byte

// LoadRules parses the user's rules and the built-in rules into one ordered
// set: user rules first, so they win, then the built-ins. userRules may be
// empty. Every problem found is reported, each naming its rule; two rules
// with the same id are an error, also when one is a built-in.
func LoadRules(userRules []byte, opts Options) (*RuleSet, error) {
	return load(userRules, builtinRules, opts)
}

func load(user, builtin []byte, opts Options) (*RuleSet, error) {
	userSet, userErr := parseRules(user, "user rules")
	builtinSet, builtinErr := parseRules(builtin, "built-in rules")
	errs := []error{userErr, builtinErr}

	rules := make([]rule, 0, len(userSet)+len(builtinSet))
	rules = append(rules, userSet...)
	rules = append(rules, builtinSet...)
	first := make(map[string]*rule, len(rules))
	for i := range rules {
		r := &rules[i]
		if f, dup := first[r.id]; dup {
			errs = append(errs, fmt.Errorf("duplicate rule id %q: %s line %d and %s line %d", r.id, f.source, f.line, r.source, r.line))
			continue
		}
		first[r.id] = r
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &RuleSet{rules: rules, internal: newHostSet(opts.InternalHosts)}, nil
}

// Classify returns the class of one sample and the id of the rule that
// decided it. The first matching rule wins. When none matches, a failed call
// to a host that is not ours is ClassDependency (FallbackOutbound), and
// anything else is ClassCode (FallbackOurs).
//
// Classify sees one sample, so it cannot apply corroboration: a sample decided
// by a needs_corroboration rule keeps that rule's class here. Use Group to
// classify a window's samples together.
func (rs *RuleSet) Classify(s Sample) (class Class, ruleID string) {
	class, ruleID, _ = rs.classify(s)
	return class, ruleID
}

// classify is Classify that also says whether the deciding rule needs
// corroboration.
func (rs *RuleSet) classify(s Sample) (class Class, ruleID string, weak bool) {
	in := rs.prepare(&s)
	for i := range rs.rules {
		if r := &rs.rules[i]; r.matches(&in) {
			return r.class, r.id, r.needsCorroboration
		}
	}
	// A third party answering 4xx (400 bad request, 401 bad key, 422) is
	// rejecting what we sent, usually after our own change; the rules above
	// already catch the 4xx that mean their side (402 account, 429 limit,
	// expired tokens). Only 5xx and failures with no status are theirs.
	if s.Outbound && !rs.internal.contains(in.peer) && (s.HTTPStatus < 400 || s.HTTPStatus >= 500) {
		return ClassDependency, FallbackOutbound, false
	}
	return ClassCode, FallbackOurs, false
}

// maybeProvider reports whether s, which no rule matched, could be a
// provider's failure:
//   - it names a third-party host, and a 5xx or "Service Unavailable"
//     (`Post "https://api.stripe.com/v1/charges": 502 Bad Gateway`);
//   - it names no host and says "Service Unavailable", HTTP's text for a 503; or
//   - it names no host, and would match a rule of another class if the host it
//     called were a third party: "context deadline exceeded" with no address.
//     The outbound fallback does not count, or every error without a host would.
//
// "Service Unavailable" is not a rule, because our own services say it too: it
// is a reason to doubt, not evidence against a provider. When the last status
// in the message is a 4xx, the call was rejected for what we sent, whatever
// the wrapper around it says.
func (rs *RuleSet) maybeProvider(s *Sample) bool {
	in := rs.prepare(s)
	status := lastMessageStatus(s.Message)
	unavailable := strings.Contains(in.message, "service unavailable") && (status == 0 || status >= 500)
	if in.peer != "" {
		return in.thirdParty && (status >= 500 || unavailable)
	}
	if unavailable {
		return true
	}
	in.thirdParty = true
	for i := range rs.rules {
		if r := &rs.rules[i]; r.matches(&in) {
			return r.class != ClassCode
		}
	}
	return false
}

// input is a sample prepared for matching: lower-cased text and its peer.
type input struct {
	s             *Sample
	message       string // lower-case
	exceptionType string // lower-case
	serverAddress string // lower-case
	peer          string // host the failed call went to, or ""
	thirdParty    bool   // peer is known and is not one of our hosts
}

func (rs *RuleSet) prepare(s *Sample) input {
	peer := peerOf(s)
	return input{
		s:             s,
		message:       strings.ToLower(s.Message),
		exceptionType: strings.ToLower(s.ExceptionType),
		serverAddress: strings.ToLower(s.ServerAddress),
		peer:          peer,
		thirdParty:    peer != "" && !rs.internal.contains(peer),
	}
}

// peerOf returns the host a failed call went to: the server address of an
// outbound sample, or else the last host named in the message. Error
// messages wrap from the outside in (Go's client writes
// `Post "http://mockpay:8090/v1/charges": context deadline exceeded`), so the
// last host is the innermost call, the one that failed first. Peer is used
// only when neither names a host. It does not make the sample outbound: the
// status in a log is often the one we answered with (ADR-0024).
func peerOf(s *Sample) string {
	if s.Outbound {
		if h := hostOf(s.ServerAddress); h != "" {
			return h
		}
	}
	if h := lastMessageHost(s.Message); h != "" {
		return h
	}
	return PeerHost(s.Peer)
}

// PeerHost reduces a Sample.Peer to the lower-case name peers are compared
// by. It is a host as in an address, or a provider's name with its spaces
// turned into hyphens ("Acme Payments" is "acme-payments"). Anything else in
// a URL, such as a password or a query, is dropped.
func PeerHost(peer string) string {
	if h := hostOf(peer); h != "" {
		return h
	}
	return hostOf(strings.Join(strings.Fields(peer), "-"))
}

// urlAuthority finds the host[:port] part of URLs in free text. Quotes and
// backslashes end it, so URLs inside escaped JSON are found too.
var urlAuthority = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://([^\s/?#"'<>\\]+)`)

// hostArgument finds a host written as an argument, as Python's urllib3 (under
// requests) names it with no URL:
// `HTTPConnectionPool(host='agent', port=8080): Max retries exceeded with url: /prompt`.
var hostArgument = regexp.MustCompile(`(?i)\bhost=\\?['"]([^\s'"\\]+)\\?['"]`)

// MessageHosts returns every host named in text, as URLs or host arguments,
// in the order found, lower case and without duplicates. It finds hosts the
// way fingerprinting does; an evidence bundle lists them (ADR-0017).
func MessageHosts(text string) []string {
	var out []string
	for _, re := range []*regexp.Regexp{urlAuthority, hostArgument} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if h := hostOf(m[1]); h != "" && !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	return out
}

// lastMessageHost returns the host of the last URL or host argument in msg.
func lastMessageHost(msg string) string {
	last, host := -1, ""
	for _, re := range []*regexp.Regexp{urlAuthority, hostArgument} {
		all := re.FindAllStringSubmatchIndex(msg, -1)
		if len(all) == 0 {
			continue
		}
		if m := all[len(all)-1]; m[2] > last {
			last, host = m[2], msg[m[2]:m[3]]
		}
	}
	if last < 0 {
		return ""
	}
	return hostOf(host)
}

// messageStatus finds an HTTP status in free text, in the forms common clients
// write: "HTTP 503", "HTTP/1.1 503", "status code: 503", "StatusCode=503", "HTTP
// Error 503" (Python's urllib), "response code: 503" (Java, Node's got), "502 Bad
// Gateway" (Go), "503 Server Error" (Python's requests), "protocol=h2, code=503"
// (OkHttp) and "returned 503".
var messageStatus = regexp.MustCompile(`(?i)\b(?:http(?:/[0-9.]+)?(?: error)?|status(?:[ _-]?code)?|response code|protocol=[^\s,]+, code)\\?["']?\s*[:=]?\s*([1-5][0-9]{2})\b|` +
	`\b(?:returned|answered|responded with) ([45][0-9]{2})\b|` +
	`\b([45][0-9]{2}) (?:(?:server|client|internal server) error|bad gateway|service unavailable|gateway time-?out|` +
	`bad request|unauthorized|forbidden|not found|conflict|unprocessable (?:entity|content)|too many requests)\b`)

// lastMessageStatus returns the last HTTP status named in msg, or 0. As for
// hosts, the last one is the innermost call's: in "HTTP 502: mockpay rejected
// the charge: HTTP 400" the provider answered 400, and the 502 is ours.
func lastMessageStatus(msg string) int {
	all := messageStatus.FindAllStringSubmatch(msg, -1)
	if len(all) == 0 {
		return 0
	}
	m := all[len(all)-1]
	n, _ := strconv.Atoi(m[1] + m[2] + m[3]) // three digits: only one of them is not empty
	return n
}

// hostOf reduces an address ("mockpay", "mockpay:8090", "[::1]:8080",
// "http://user@mockpay:8090/x") to its lower-case host name.
func hostOf(addr string) string {
	h := strings.ToLower(strings.TrimSpace(addr))
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+3:]
	}
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	// Punctuation of the sentence around the address: no host holds it.
	if i := strings.IndexAny(h, ",;!)}`"); i >= 0 {
		h = h[:i]
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.TrimRight(strings.TrimLeft(h, "["), "].")
	// Only an IPv6 address keeps a colon ("]:0" is no host), and no host
	// holds white space or control characters.
	if strings.Contains(h, ":") && net.ParseIP(h) == nil ||
		strings.IndexFunc(h, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return ""
	}
	return h
}

// hostSet is the set of our own hosts.
type hostSet struct {
	exact    map[string]bool
	suffixes []string // ".svc.cluster.local": that domain and any host under it
}

func newHostSet(hosts []string) hostSet {
	set := hostSet{exact: make(map[string]bool, len(hosts))}
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if domain, ok := strings.CutPrefix(h, "."); ok {
			if d := hostOf(domain); d != "" {
				set.suffixes = append(set.suffixes, "."+d)
			}
			continue
		}
		if h := hostOf(h); h != "" {
			set.exact[h] = true
		}
	}
	return set
}

func (hs hostSet) contains(host string) bool {
	if host == "" {
		return false
	}
	if hs.exact[host] {
		return true
	}
	for _, suffix := range hs.suffixes {
		if host == suffix[1:] || strings.HasSuffix(host, suffix) {
			return true
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		// Private, loopback and link-local addresses (pod and VPC IPs) are
		// inside our own network.
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	// A cluster DNS name starts with the service name:
	// "wallet-service.payments.svc.cluster.local" is wallet-service. A public
	// name does not count: a service called "api" does not make
	// "api.stripe.com" ours (ADR-0022).
	label, rest, ok := strings.Cut(host, ".")
	return ok && hs.exact[label] && isClusterSuffix(rest)
}

// clusterSuffixes end the names that private DNS gives a service: Kubernetes
// (with or without the cluster domain), Consul, and the usual private zones.
var clusterSuffixes = []string{"svc", "local", "internal", "consul", "lan", "localdomain", "localhost"}

// publicTLDs are the endings that make a name with two labels public. They
// tell "mockpay.com" from the Kubernetes short name "mockpay.payments". Any
// other ending counts as a namespace, also one that is a top-level domain too
// ("app", "dev", "qa"): the first label is already one of our own names, and
// calling our service a third party would hide our own failure (ADR-0022).
var publicTLDs = map[string]bool{
	"com": true, "net": true, "org": true, "edu": true, "gov": true, "mil": true,
	"info": true, "biz": true, "io": true, "co": true, "ai": true,
}

// isClusterSuffix reports whether rest, what follows the first label of a
// host, belongs to private cluster DNS: it holds a clusterSuffixes ending, or
// is one label, a Kubernetes namespace, that is not in publicTLDs.
func isClusterSuffix(rest string) bool {
	last := rest[strings.LastIndex(rest, ".")+1:]
	if slices.Contains(clusterSuffixes, last) || strings.Contains(rest, ".svc.") {
		return true
	}
	return last == rest && rest != "" && !publicTLDs[rest]
}
