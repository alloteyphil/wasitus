package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// expiredTLS serves a certificate that ran out 30 days before fixedNow, like
// mockpay in badcert mode, and returns its host:port.
func expiredTLS(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:   fixedNow.Add(-120 * 24 * time.Hour), NotAfter: fixedNow.Add(-30 * 24 * time.Hour),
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
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = c.(*tls.Conn).Handshake(); c.Close() }()
		}
	}()
	return ln.Addr().String()
}

// Prometheus only, with an expired certificate listed (ADR-0014). The check
// describes now, so it decides only when the window reaches now.
func TestPrometheusOnlyExpiredCertificate(t *testing.T) {
	cert := expiredTLS(t)
	cfgFor := func(winFrom time.Time) string {
		prom := httptest.NewServer(&fakePrometheus{base: 600, window: 600, errBase: 1, errWindow: 300, winFrom: winFrom})
		t.Cleanup(prom.Close)
		return promConfig(prom.URL) + fmt.Sprintf("expiry:\n  certificates: [%q]\n  credentials:\n    - {name: mockpay API key, expires: 2027-01-01}\n", cert)
	}

	t.Run("window reaches now: expiry, low", func(t *testing.T) {
		from := fixedNow.Add(-15 * time.Minute)
		code, got, errOut := runTimelineWindow(t, cfgFor(from), from.Format(time.RFC3339), fixedNow.Format(time.RFC3339))
		if code != exitOK {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		v := got.Verdict
		if v == nil || v.Label != "EXTERNAL / expiry" || v.Confidence != "low" {
			t.Fatalf("verdict = %+v", v)
		}
		joined := strings.Join(v.Evidence, "\n")
		for _, w := range []string{"certificate " + cert + " is expired now, while errors rose",
			"certificate " + cert + " expired at 2026-10-27 10:00 UTC and was still expired when checked"} {
			if !strings.Contains(joined, w) {
				t.Errorf("evidence missing %q:\n%s", w, joined)
			}
		}
		if strings.Contains(joined, "API key") {
			t.Errorf("a credential valid until 2027 is not evidence:\n%s", joined)
		}
	})

	t.Run("past window: not evidence about then", func(t *testing.T) {
		from := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
		code, got, errOut := runTimelineWindow(t, cfgFor(from), "2026-11-26T09:00:00Z", "2026-11-26T09:15:00Z")
		if code != exitOK {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		if v := got.Verdict; v == nil || v.Label != "UNKNOWN" || strings.Contains(strings.Join(v.Evidence, "\n"), cert) {
			t.Errorf("verdict = %+v; a certificate expired today says nothing about this window", v)
		}
	})
}

func TestExpiryCheckFailureIsNamed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	ln.Close()
	from := fixedNow.Add(-15 * time.Minute)
	prom := httptest.NewServer(&fakePrometheus{base: 600, window: 6000, errBase: 1, errWindow: 10, winFrom: from})
	defer prom.Close()
	code, got, errOut := runTimelineWindow(t, promConfig(prom.URL)+fmt.Sprintf("expiry:\n  certificates: [%q]\n", closed),
		from.Format(time.RFC3339), fixedNow.Format(time.RFC3339))
	if code != exitPartial || !strings.Contains(errOut, "expiry") {
		t.Fatalf("exit %d, stderr %q; want partial naming the failed check", code, errOut)
	}
	joined := strings.Join(got.Verdict.Evidence, "\n")
	if !strings.Contains(joined, "an expiry check failed") || strings.Contains(joined, "change source") {
		t.Errorf("evidence:\n%s", joined)
	}
}
