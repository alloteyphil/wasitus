# ADR-0014: Certificate, domain and credential expiry checks

Date: 1 Dec 2026 · Status: accepted

Implementation notes: "the window reaches now" means it ends at most 10
minutes before the run. Items that are fine are not mentioned at all (the
planned "valid until" note was left out: it adds noise to every verdict and
says nothing about the incident). Credential dates are `2026-12-05`
(midnight UTC) or RFC 3339.

## Context

Expiry is a common external cause: a provider's TLS certificate lapses, a
domain is not renewed, an API key or token reaches its end date. wasitus
already classifies expiry from error text (`x509: certificate has expired`,
`ExpiredToken`) when an error source is configured. `docs/PLAN.md` adds
"certificate, domain and token expiry checks" to v0.2, as evidence that does
not depend on any observability backend.

The trap: a check runs **now**, but an investigation is often about **then**.
A certificate that expired last night and was renewed this morning looks
healthy today; a key that expires tomorrow says nothing about an incident
last week. Each kind of check can answer a different question honestly:

| Check | Can tell | Cannot tell |
|---|---|---|
| TLS handshake to a provider host | the certificate served now, its `NotBefore` and `NotAfter` | what was served during a past window, except that a certificate with `NotBefore` after the window was not the one served then |
| Domain registration (RDAP) | the registration's expiry date and last change | DNS problems; whether the domain resolved during the window |
| Credentials | only what the user writes down: a key's known expiry date | anything about keys nobody listed |

## Decision

### Config

```yaml
expiry:
  certificates:                 # TLS handshake, port 443 unless given
    - api.mockpay.example
    - payments.example.org:8443
  domains: [mockpay.example]     # RDAP, via the registry's public RDAP server
  credentials:                  # written down by the user, never the secret
    - name: mockpay API key
      expires: 2026-12-05
```

Checks run only when listed. Nothing is discovered automatically: wasitus
does not scan the hosts it sees in errors, so it contacts nothing the user did
not name.

### What each check reports

- **Certificates**: connect, complete the handshake *without* verifying
  (an expired certificate must still be read), and report the leaf's
  `NotBefore`/`NotAfter`. The handshake is the only traffic; no HTTP request
  is sent. A connection that fails is reported as a failed check, not as an
  expired certificate.
- **Domains**: one RDAP lookup per domain (`https://rdap.org/domain/<name>`
  redirects to the registry), reading the `expiration` event. The domain name
  is sent to that public service; the README says so, and a user can leave
  `domains` empty.
- **Credentials**: compared with the window; no network.

Each finding becomes an event on the timeline only when it is relevant to the
window: an expiry inside the window or before it with nothing newer, or a
certificate whose `NotBefore` is after the window starts (it replaced
something). Otherwise it is listed as a one-line note ("mockpay certificate
valid until 2027-03-01").

### Verdict

Evidence, like status pages (ADR-0013), with one deciding rule:

1. An expiry that falls inside the window, or before it while the window
   reaches **now** (the thing is still expired), is listed on every verdict.
2. With error samples, nothing changes; when the verdict is already
   `EXTERNAL / expiry`, the line says it matches.
3. Without an error source (Prometheus only): errors rose by at least 5
   points and a listed certificate or credential is expired right now,
   during a window that reaches now → `EXTERNAL / expiry`, **low**.
4. A past incident with a healthy certificate today is never evidence either
   way; the evidence says the check reflects now.

### Lab

mockpay's `badcert` mode already serves an expired certificate. The lab
config lists `mockpay:8443` under `certificates`, so S5 shows the check.

## Consequences

- Expiry evidence without SigNoz, and a timeline note that makes a renewed
  certificate visible ("a new certificate since 10:32").
- The check is honest about time: it describes now, and only decides when the
  window reaches now.
- Domains require a call to a public RDAP service; it is opt-in per domain.
- Credential expiry is only as good as the dates the user writes down.
