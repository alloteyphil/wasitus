package bundle

import (
	"maps"
	"net"
	"regexp"
	"slices"
	"strings"

	"github.com/alloteyphil/wasitus/internal/collector/statuspage"
	"github.com/alloteyphil/wasitus/internal/fingerprint"
	"github.com/alloteyphil/wasitus/internal/redact"
)

// headerNote is the header's first line.
const headerNote = "Known patterns are redacted: email addresses, phone and card numbers, tokens and " +
	"other secrets with a known shape (internal/redact). People's names and other details in titles " +
	"and error messages, the names listed here (but for known patterns in probe targets), the traffic " +
	"volumes and the user rules file (rules_file: true) are not: read the whole bundle before you share it."

// Redact makes b safe to write (ADR-0017 decisions 3 and 4), in place, and
// fills its header. Free text goes through r. Structural values (IDs, the
// structural event attributes in EventAttrs, hosts, services, times, counts)
// are kept as they are. Event links, event attributes EventAttrs does not
// name, and sample attributes outside sampleAttrKeys (the keys the rules
// read, fingerprint.RuleSet.AttrKeys) are dropped.
func (b *Bundle) Redact(r *redact.Redactor, sampleAttrKeys []string) {
	for i := range b.Events {
		e := &b.Events[i]
		e.Title = r.String(e.Title)
		e.Link = ""
		e.Attrs = eventAttrs(e.Attrs, r)
	}
	for i := range b.ErrorQueries {
		q := &b.ErrorQueries[i]
		for j := range q.Samples {
			s := &q.Samples[j]
			s.Message = r.String(s.Message)
			s.ExceptionType = r.String(s.ExceptionType)
			s.Peer = fingerprint.PeerHost(s.Peer) // all the analysis reads of it
			s.Attrs = sampleAttrs(s.Attrs, sampleAttrKeys, r)
		}
		q.Warnings = redactAll(q.Warnings, r)
		q.Error = r.String(q.Error)
	}
	for i := range b.TrafficQueries {
		q := &b.TrafficQueries[i]
		q.Warnings = redactAll(q.Warnings, r)
		q.Error = r.String(q.Error)
	}
	// A probe target is usually the probed URL, which may carry credentials;
	// the verdict does not decide on it, it only names it.
	for i := range b.Probes {
		b.Probes[i].Target = r.String(b.Probes[i].Target)
	}
	b.Failures = redactAll(b.Failures, r)
	b.Header = b.header()
}

func eventAttrs(in map[string]string, r *redact.Redactor) map[string]string {
	var out map[string]string
	for k, v := range in {
		kind, ok := EventAttrs[k]
		if !ok {
			continue
		}
		if kind == FreeText {
			v = r.String(v)
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}

func sampleAttrs(in map[string]string, keep []string, r *redact.Redactor) map[string]string {
	var out map[string]string
	for _, k := range keep {
		v, ok := in[k]
		if !ok {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = r.String(v)
	}
	return out
}

func redactAll(in []string, r *redact.Redactor) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = r.String(s)
	}
	return out
}

// ipv4 finds IPv4 addresses, which redaction keeps on purpose.
var ipv4 = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

// ipv6Candidate finds runs of hex digits, colons and dots (an IPv6 address
// may end in a dotted quad); ipAddresses decides which are addresses.
var ipv6Candidate = regexp.MustCompile(`[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*`)

// ipAddresses returns the IPv4 and IPv6 addresses in text. An IPv6 address
// must not run into a letter, digit or _ ("Cache::Get" and "Option::unwrap"
// are not addresses), have two non-empty groups (not "::" or "::1") and
// parse. A key glued on with one colon ("ip:2001:db8::1") is cut off; one
// glued on with "::" is code. IPv4-mapped addresses are listed by their IPv4
// part.
func ipAddresses(text string) []string {
	out := ipv4.FindAllString(text, -1)
	for _, loc := range ipv6Candidate.FindAllStringIndex(text, -1) {
		if loc[1] < len(text) && isWordByte(text[loc[1]]) {
			continue
		}
		c := text[loc[0]:loc[1]]
		if loc[0] > 0 && isWordByte(text[loc[0]-1]) {
			i := strings.IndexByte(c, ':')
			if strings.HasPrefix(c[i:], "::") {
				continue
			}
			c = c[i+1:]
		}
		c = strings.TrimRight(c, ".")
		groups := 0
		for _, g := range strings.Split(c, ":") {
			if g != "" {
				groups++
			}
		}
		if ip := net.ParseIP(c); groups >= 2 && ip != nil && ip.To4() == nil {
			out = append(out, ip.String())
		}
	}
	return out
}

func isWordByte(b byte) bool {
	return b == '_' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

// header lists what the bundle holds that redaction keeps.
func (b *Bundle) header() Header {
	sets := map[string]map[string]bool{}
	add := func(set, v string) {
		if v = strings.TrimSpace(v); v == "" {
			return
		}
		if sets[set] == nil {
			sets[set] = map[string]bool{}
		}
		sets[set][v] = true
	}
	// ips lists the IP addresses and the hosts (URLs, host='...') that free
	// text names: redaction keeps both.
	ips := func(texts ...string) {
		for _, t := range texts {
			for _, ip := range ipAddresses(t) {
				add("ip", ip)
			}
			for _, h := range fingerprint.MessageHosts(t) {
				if net.ParseIP(h) == nil {
					add("host", h)
				}
			}
		}
	}
	for _, h := range b.InternalHosts {
		add("host", h)
	}
	for _, e := range b.Events {
		add("service", e.Service)
		// GitHub change IDs are "github:owner/repo:kind:id".
		if rest, ok := strings.CutPrefix(e.ID, "github:"); ok {
			repo, _, _ := strings.Cut(rest, ":")
			add("repo", repo)
		}
		if e.Source == statuspage.Source {
			add("provider", e.Attrs[statuspage.AttrProvider])
			for _, h := range strings.Split(e.Attrs[statuspage.AttrHosts], ",") {
				add("host", h)
			}
		}
		ips(e.Title)
		for _, v := range e.Attrs {
			ips(v)
		}
	}
	for _, q := range b.ErrorQueries {
		for _, s := range q.Samples {
			add("service", s.Service)
			add("host", s.ServerAddress)
			add("host", s.Peer)
			ips(s.Message, s.ServerAddress)
			for _, v := range s.Attrs {
				ips(v)
			}
		}
		ips(q.Warnings...)
		ips(q.Error)
	}
	volumes := false
	for _, q := range b.TrafficQueries {
		for svc, buckets := range q.Buckets {
			add("service", svc)
			volumes = volumes || len(buckets) > 0
		}
		ips(q.Warnings...)
		ips(q.Error)
	}
	for _, p := range b.Probes {
		add("provider", p.Provider)
		add("probe", p.Target)
		ips(p.Target)
		for _, h := range p.Hosts {
			add("host", h)
		}
	}
	for _, x := range b.Expiries {
		add("expiry", x.Subject)
	}
	ips(b.Failures...)
	list := func(set string) []string {
		if len(sets[set]) == 0 {
			return nil
		}
		return slices.Sorted(maps.Keys(sets[set]))
	}
	return Header{
		Note:           headerNote,
		Services:       list("service"),
		Hosts:          list("host"),
		IPAddresses:    list("ip"),
		Repositories:   list("repo"),
		Providers:      list("provider"),
		ProbeTargets:   list("probe"),
		ExpirySubjects: list("expiry"),
		TrafficVolumes: volumes,
		RulesFile:      b.Rules != "",
	}
}
