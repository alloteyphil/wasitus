# ADR-0010: Relayed errors need corroboration

Date: 1 Dec 2026 · Status: accepted

## Context

Fingerprinting decides one error sample at a time. Some evidence cannot be
judged that way:

- **A bare 402 or 429.** When a provider suspends us or rate-limits us, each of
  our services passes the status back up the chain; wallet-service logs just
  `HTTP 402`. So the built-in rules counted status 402 as `account` and 429 as
  `limit` whoever reported it. But our own code can send them too: our own rate
  limiter after we lowered its limit answers 429, and wasitus called that a
  provider limit, `EXTERNAL / limit`.
- **`ServiceUnavailable` with no address.** A provider's 503 reaches the top of
  the chain as `... HTTP 503 ServiceUnavailable` with no URL to check, so the
  word alone counted as `dependency`. Our own overloaded service saying the
  same thing was called a third-party outage.

These were listed as known limits in `internal/fingerprint/doc.go`. The
rule could not tell the two apart by looking at one sample, because the
relayed sample and our own sample look the same.

What does tell them apart is the rest of the window. When the provider really
failed, the client span where we called it is there too, with the provider's
address and its status (in the lab: wallet-service → mockpay, 402). When our
own service sent the status, no such call exists.

## Decision

1. A rule may set `needs_corroboration: true`. Built-in relayed rules use it:
   `account-status-relayed` (bare 402, or its text "payment required"), `limit-status-relayed` (bare 429) and
   `dependency-unavailable-relayed` (`ServiceUnavailable` without a
   third-party address). They come last in `rules.yaml` so they never shadow a
   stronger rule.
2. The strong forms stay in the main rules: a 402, 429 or 502–504 on an
   outbound call to a third party, the specific words (`AccountSuspended`,
   `RateLimited`, ...), and `ServiceUnavailable` next to a third-party URL.
3. `Group` classifies every sample first, notes which classes some sample has
   from a rule **without** the flag (or from the outbound fallback), and only
   then keeps a flagged sample's class if its class is in that set. Otherwise
   the sample becomes `code` with rule ID `fallback-uncorroborated`.
   Corroboration is per class: a provider outage does not make our own 429 a
   provider limit.
4. `Classify`, which sees one sample, still returns the rule's class; its doc
   says so. Everything that counts errors for a verdict goes through `Group`,
   including the baseline error counts in `cmd/wasitus`.
5. The flag is not allowed on class `code`, where it would do nothing.

## Consequences

- Our own 402, 429 or `ServiceUnavailable` now gives `OUR_SIDE` evidence
  instead of blaming a provider.
- A setup that records **only** bare statuses, with no client spans to the
  provider and no provider words in any message, now reads a real provider
  402/429 as code. That needs instrumentation we cannot see; the scenario lab
  (and any OpenTelemetry HTTP client) records the client span, so S2, S3, S4
  and S7 are unchanged. Users in that situation can add a rule without the flag
  for their provider.
- The result for one sample depends on the other samples in the window. That is
  still deterministic (ADR-0004): the same samples give the same report in any
  order, which a test checks.
- Specific provider words (`AccountSuspended`, `RateLimited`, quota exceeded)
  still count without corroboration; our own code rarely says them. That
  remains a documented limit.
