# ADR-0015: Synthetic dependency probes

Date: 2 Dec 2026 · Status: proposed

## Context

Status pages (ADR-0013) cover providers that publish one, and only for the
outages they choose to declare. Many providers in our markets have no status
page, or update it late. `docs/PLAN.md` adds "synthetic dependency probes" to
v0.2: a regular request to a provider's endpoint that records whether it
answered.

The ADR-0014 problem applies here too: wasitus runs **now**, but the question
is usually about **then**. There are two ways to get probe results, and they
answer different questions:

| Probe | Can tell | Cannot tell |
|---|---|---|
| History: a prober that ran during the window (Prometheus `blackbox_exporter`, whose `probe_success` series is 1 or 0 per probe) | whether the provider answered, minute by minute, *during the incident*, from the network the services use | anything before the prober was set up; minutes the prober itself was down |
| Live: wasitus sends one request when it runs | whether the provider answers *now*, from the machine running wasitus | anything about the past; anything about the servers' network (a laptop on office Wi-Fi is not the payment service's network) |

A failed probe also does not always mean the provider is down. If our own
outbound network fails (NAT gateway, DNS, firewall, proxy), every probe fails
at the same time, and the cause is on our side. A single probe cannot tell
these two cases apart. A second probe that stayed healthy can.

## Decision

### Config

```yaml
probes:
  probe_label: instance                          # default: blackbox_exporter's target label
  targets:
    - provider: mockpay                          # the name used in evidence (as in status_pages)
      target: https://api.mockpay.example/v1/ping
      hosts: [api.mockpay.example]               # optional: hosts that are this provider
      live: false                                # optional: also probe once now (evidence only)
    - provider: smsgw
      target: https://api.smsgw.example/health
```

- Probe history is read from `sources.prometheus` (ADR-0012), so it needs no
  new source or credential. Without a Prometheus source, only live probes run
  and the timeline says so.
- Query: `min_over_time(probe_success{<probe_label>="<target>"}[1m])` with a
  1-minute step, so one failed probe inside a step is not lost. The query is
  sent in the same chunks as other range queries.
- Nothing is discovered automatically. wasitus probes and queries only the
  targets listed, as with expiry checks.

### Events

- **Failure runs.** Two or more consecutive failing steps (value 0) make one
  event: kind `external`, source `probe`, title
  `<provider> probe failing (<target>)`, time = first failing step,
  end = first passing step after it (or open). A single failing minute is a
  blip, counted in a note but not an event.
- **Gaps are not failures.** Steps with no sample mean the prober was not
  running or not scraped. A target with no samples in the window gets a
  warning ("no probe history for mockpay"), never the message "healthy".
- **Live probe.** One `GET` request per listed target. It does not follow
  redirects, sends no credentials, reads no body, and times out after 5
  seconds. A 2xx or 3xx answer passes; anything else, or no answer, fails.
  The result is a note, shown only when the window reaches now (ends at most 10
  minutes before the run, as in ADR-0014): "mockpay probe from this machine
  now: failed (503)". Live probes never become events and never decide.

### Verdict

Evidence first, as for status pages. The rule that decides the verdict is
stricter, because of the network case:

1. **Every verdict** lists failure runs that overlap the first symptom (from
   5 minutes before it to the end of the window). Probe times come from a
   machine, so the allowance is shorter than for status pages. Example:
   "mockpay probe failed from 10:31 to 10:52".
2. **Several providers failing together.** When the probes of two or more
   providers each have a failure run overlapping the first symptom, the
   evidence says "probes to several providers failed together; check our
   outbound network", and rules 3 and 4 do not apply.
3. **With error samples**, when the verdict is already `EXTERNAL / dependency`
   and the failing probe's provider matches the failing peer (`hosts`, as in
   ADR-0013), the evidence says so. Confidence is unchanged: the class rules
   already decided.
4. **Without an error source** (Prometheus only), when the 5xx rate rose by at
   least 5 points over baseline and one provider has a failure run
   overlapping the first symptom: `EXTERNAL / dependency`, with confidence
   - **medium** when another listed provider's probe has samples and stays
     healthy during that run (our network worked);
   - **low** otherwise (nothing to compare against).
   If a status page incident (ADR-0013 rule 3) also applies, this rule
   decides and the status page adds an evidence line.
5. Account, limit and expiry causes are never inferred from a probe.

### Lab

- mockpay gets `GET /v1/ping`: 503 in `outage`, a delay longer than the probe
  timeout in `slow`, 200 otherwise. `/healthz` stays healthy in every mode so
  that Docker's health check keeps working.
- The Prometheus profile adds `prom/blackbox-exporter` (pinned version),
  probing mockpay's `/v1/ping` and a second, always-healthy lab endpoint as
  the comparison probe for rule 4.
- `wasitus.lab-prometheus.yaml` lists both probes. S2 (provider outage) on
  Prometheus then reaches `EXTERNAL / dependency` at **medium**, and S1
  (bad deploy) shows that a healthy probe adds nothing.

## Consequences

- Provider outages can be detected with no status page and no SigNoz, using a
  prober many Prometheus setups already run.
- One new rule (4) and one new guard (2). Everything else adds evidence only.
- A verdict from probes is only as good as the prober's network position.
  Rule 2 and the medium/low split make an outbound-network failure visible
  instead of blaming a provider.
- Teams without `blackbox_exporter` get only live probes, which can never
  explain a past incident. The README says this directly.
- Considered and rejected: wasitus running its own prober in the background.
  That would need a long-running process and stored state, against
  ADR-0003 (read-only, local-first, run on demand).
- No new Go dependency: history uses the existing Prometheus client, and live
  probes use `net/http`.
