# ADR-0013: Provider status pages as external evidence

Date: 1 Dec 2026 · Status: accepted

Implementation note: matching an incident to "the failing peer" uses the
hosts each error group's failed calls went to (`fingerprint.Group.Peers`),
then the error text, because a client span that fails with a bare status
names its peer only in its server address.

## Context

When a provider has an outage, it usually says so on its status page. Today a
human can paste that into the changes file as an `external` event, and it
appears on the timeline, but the verdict ignores external events entirely.
v0.2 adds status pages as a source (`docs/PLAN.md`), which raises two
questions: which formats to read, and how much a provider's own "we have an
incident" may move the verdict.

**Format.** Many providers host their status page on Atlassian Statuspage,
which serves a public, unauthenticated JSON API with the same shape for every
page: `GET <page>/api/v2/incidents.json` returns the last 50 incidents, each
with `name`, `status` (investigating, identified, monitoring, resolved,
postmortem), `impact` (none, minor, major, critical), `created_at`,
`started_at`, `resolved_at`, `shortlink` and the affected `components`. Other
hosts (incident.io, Instatus, Better Stack) have their own formats.

**What a status page proves.** A declared incident is strong evidence that
the provider had a problem, and weak evidence that *our* incident was that
problem: it may affect a component we do not use, a region we are not in, or
start after our errors did. And a status page never shows problems specific
to one customer: a suspended account, our own rate limit, or our expired API
key do not appear there. Its absence proves nothing.

## Decision

### Source and events

```yaml
sources:
  status_pages:
    - provider: mockpay                       # the name used in evidence
      url: https://status.mockpay.example     # Statuspage page; /api/v2/incidents.json is appended
      hosts: [api.mockpay.example]            # optional: hosts that are this provider
      components: [Payments API]              # optional: only incidents touching these
```

- Atlassian Statuspage format only in v0.2. Other formats get their own ADR
  when someone needs them.
- Each incident overlapping the window (plus lookback) becomes one event:
  kind `external`, source `statuspage`, title
  `<provider> status: <name> (<impact>)`, time `started_at` (else
  `created_at`), end `resolved_at`, link the `shortlink` when it is an http(s)
  URL. Severity: critical and major → critical, minor → warning, none → info.
- Read-only, unauthenticated, one GET per page per run. A page that fails is
  a collector failure like any other source, and is **not** read as "no
  incident": the verdict names it as missing.

### Verdict

Evidence, never a trump card:

1. **Every verdict** lists provider incidents that overlap the first symptom
   (from 15 minutes before it to the end of the window):
   "mockpay's status page reported 'Payments degraded' (major) from 10:32".
   It is shown even when the verdict blames a change, so a responder sees the
   coincidence, but it does not change that verdict.
2. **With error samples**, when the verdict is `EXTERNAL / dependency` and the
   incident's provider matches the failing peer (`hosts`, or the provider
   name as a host label), the evidence says so; confidence is unchanged.
   The class rules already decided; the status page agrees with them.
3. **Without an error source** (Prometheus only, ADR-0012), the 5xx rate rose
   by at least 5 points over baseline, and a major or critical incident
   overlaps the first symptom: `EXTERNAL / dependency`, confidence **low**.
   This is the one case where a status page decides, because nothing else
   can, and low confidence says it is a correlation, not a classification.
4. An incident of impact `none`, or one only on components the config does
   not list, is shown on the timeline but never used as evidence.
5. Account, limit and expiry causes are never inferred from a status page.

### Lab

mockpay serves a Statuspage-shaped `/status/api/v2/incidents.json`: switching
to `outage`, `slow` or `badcert` opens an incident (major, minor, major) and
switching back to `healthy` resolves it. `suspended` and `ratelimit` open
nothing, as on a real status page, so scenarios S3, S4 and S7 also test that
wasitus does not need one.

## Consequences

- Cheap external evidence for every backend, and the first verdict a
  Prometheus-only setup can give beyond a traffic surge, at low confidence.
- The verdict input gains provider incidents, and one new rule (3). All other
  rules are unchanged; status pages only add evidence lines.
- Statuspage's API returns the last 50 incidents; for an investigation far in
  the past, older incidents are not seen. The collector warns when the oldest
  returned incident is newer than the window.
- Times on status pages are written by people during an outage and can lag
  the real start by many minutes, hence the 15-minute allowance in rule 1.
- An incident counts when it overlaps the window, however long before it
  began. An incident a provider forgot to close stays open, so it can still
  meet rule 3; the evidence line gives its start date so the reader can judge
  it. Scheduled maintenance counts only once started.
