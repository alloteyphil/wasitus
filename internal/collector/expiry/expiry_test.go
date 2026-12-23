package expiry

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alloteyphil/wasitus/internal/collector"
	"github.com/alloteyphil/wasitus/internal/event"
)

var _ collector.Collector = (*Collector)(nil)

var now = time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)

// tlsServer serves a self-signed certificate valid from notBefore to
// notAfter, and returns its host:port. It answers nothing after the
// handshake, which is all the check needs.
func tlsServer(t *testing.T, notBefore, notAfter time.Time) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_ = conn.(*tls.Conn).Handshake()
				conn.Close()
			}()
		}
	}()
	return ln.Addr().String()
}

func rdap(t *testing.T, answers map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[strings.TrimPrefix(r.URL.Path, "/domain/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestCollect(t *testing.T) {
	win := event.Window{From: now.Add(-2 * time.Hour), To: now}
	expired := tlsServer(t, now.Add(-90*24*time.Hour), now.Add(-30*24*time.Hour)) // ran out a month ago
	renewed := tlsServer(t, now.Add(-time.Hour), now.Add(90*24*time.Hour))        // issued inside the window
	rdapURL := rdap(t, map[string]string{
		"mockpay.example": `{"events":[{"eventAction":"registration","eventDate":"2020-01-01T00:00:00Z"},
		                               {"eventAction":"expiration","eventDate":"2026-12-01T10:30:00Z"}]}`,
	})
	c := New(Options{
		Certificates: []string{expired, renewed},
		Domains:      []string{"MockPay.example."},
		Credentials:  []Credential{{Name: "mockpay API key", Expires: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}},
		RDAPBase:     rdapURL,
	}, func() time.Time { return now })
	if c.Name() != Source {
		t.Errorf("Name() = %q", c.Name())
	}
	events, err := c.Collect(context.Background(), win)
	if err != nil {
		t.Fatal(err)
	}

	byKind := map[Kind][]Finding{}
	for _, f := range c.Findings() {
		byKind[f.Kind] = append(byKind[f.Kind], f)
		if !f.CheckedAt.Equal(now) {
			t.Errorf("%s checked at %v, want now", f.Subject, f.CheckedAt)
		}
	}
	if len(byKind[KindCertificate]) != 2 || len(byKind[KindDomain]) != 1 || len(byKind[KindCredential]) != 1 {
		t.Fatalf("findings = %+v", byKind)
	}
	for _, f := range byKind[KindCertificate] {
		switch f.Subject {
		case expired:
			if !f.ExpiredAt(now) || !f.Expires.Equal(now.Add(-30*24*time.Hour).Truncate(time.Second)) {
				t.Errorf("expired cert = %+v", f)
			}
		case renewed:
			if f.ExpiredAt(now) {
				t.Errorf("renewed cert reads as expired: %+v", f)
			}
		}
	}
	if d := byKind[KindDomain][0]; d.Subject != "mockpay.example" || !d.ExpiredAt(now) {
		t.Errorf("domain = %+v", d)
	}
	if cr := byKind[KindCredential][0]; cr.ExpiredAt(now) {
		t.Errorf("credential = %+v", cr)
	}

	// Timeline: the domain expired inside the window, the renewed cert was
	// issued inside it. The cert that ran out a month ago is outside.
	var titles []string
	for _, e := range events {
		if err := e.Validate(); err != nil {
			t.Errorf("invalid event %q: %v", e.ID, err)
		}
		titles = append(titles, e.Title)
	}
	joined := strings.Join(titles, "\n")
	for _, w := range []string{"domain mockpay.example expired", renewed + " now serves a certificate issued at this time"} {
		if !strings.Contains(joined, w) {
			t.Errorf("events missing %q:\n%s", w, joined)
		}
	}
	if len(events) != 2 {
		t.Errorf("events = %d, want 2:\n%s", len(events), joined)
	}
}

func TestCollectFailures(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	ln.Close() // nothing listens there now

	plain := httptest.NewServer(http.NotFoundHandler()) // not TLS
	defer plain.Close()
	rdapURL := rdap(t, map[string]string{"noexpiry.example": `{"events":[]}`, "garbage.example": `{`})

	c := New(Options{
		Certificates: []string{closed, strings.TrimPrefix(plain.URL, "http://")},
		Domains:      []string{"missing.example", "noexpiry.example", "garbage.example"},
		Credentials:  []Credential{{Name: "k", Expires: now}},
		RDAPBase:     rdapURL,
		Timeout:      2 * time.Second,
	}, func() time.Time { return now })
	_, err = c.Collect(context.Background(), event.Window{From: now.Add(-time.Hour), To: now})
	for _, w := range []string{"certificate " + closed, "handshake", "missing.example: RDAP answered HTTP 404", "no expiration date", "garbage.example: decode RDAP answer"} {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Errorf("err = %v, want it to mention %q", err, w)
		}
	}
	// Failed checks are not findings; the credential still is, and expiring
	// exactly now counts as expired.
	if f := c.Findings(); len(f) != 1 || f[0].Kind != KindCredential || !f[0].ExpiredAt(now) {
		t.Errorf("findings = %+v", f)
	}
}

func TestDefaultPortAndRDAP(t *testing.T) {
	c := New(Options{}, time.Now)
	if c.opts.RDAPBase != DefaultRDAP || c.opts.Timeout != 10*time.Second {
		t.Errorf("defaults = %+v", c.opts)
	}
	var dialled string
	c.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialled = addr
		return nil, net.ErrClosed
	}
	for entry, want := range map[string]string{
		"api.example":        "api.example:443",
		" api.example ":      "api.example:443",
		" api.example:8443 ": "api.example:8443",
		"[2001:db8::1]":      "[2001:db8::1]:443",
		"2001:db8::1":        "[2001:db8::1]:443",
		"[2001:db8::1]:8443": "[2001:db8::1]:8443",
	} {
		if _, err := c.certificate(context.Background(), entry, now); err == nil || dialled != want {
			t.Errorf("%q: dialled %q, err %v; want %q", entry, dialled, err, want)
		}
	}
}
