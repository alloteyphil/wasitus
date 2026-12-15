# ADR-0020: Public postmortem fixtures for the v0.3 scorecard

Date: 15 Dec 2026 · Status: accepted

## Context

v0.3 scores wasitus on incidents whose cause was settled without wasitus
([PLAN §5c](../PLAN.md)). The OpenTelemetry Demo bench covers mostly
`OUR_SIDE` faults. External causes that are hard to stage in our lab
(provider outages with a status page, expired certificates) need another
source: **public postmortems, reconstructed** into fixtures.

Evidence bundles ([ADR-0017](0017-evidence-bundles.md)) already replay
offline. Lab and OpenTelemetry Demo bundles stay under
`cmd/wasitus/testdata/bundles/`. Postmortem reconstructions are a
scorecard source, not a CI contract that a verdict must match a gold
label, so they live under `bench/postmortems/`.

Risks if we skip process:

- Fitting the fixture to the label (or the reverse) after seeing a score
  makes the scorecard measure author intent, not the rules.
- Quoting long postmortem prose into the repo raises copyright and
  identity issues; employer data is already forbidden ([ADR-0002](0002-own-data-only.md)).

## Decision

1. **Hand-built evidence bundles** under `bench/postmortems/train/` (and
   later `heldout/`). Each case has `facts.md` (observables only) and
   `bundle.json`. Labels for every case live in one sealed
   `expected.yaml`. Scoring uses `wasitus replay` and the same vocabulary
   as the OpenTelemetry Demo bench (`correct`, `abstained`, `wrong-cause`,
   `wrong-side`). Bundles must use their own sample/event ids and clocks
   that match `facts.md`; they must not be a rename of a lab scenario
   fixture (`synthetic-S*`). `accept` lists cause-specific entries
   (`EXTERNAL/dependency`) so a different external cause scores
   `wrong-cause`, not `correct`.

2. **Solo-maintainer bias control** (PLAN §5c’s “writer not told the
   cause”, adapted for one maintainer and an agent):
   - Commit `expected.yaml` and each `facts.md` **before** the bundle.
   - `facts.md` lists times, alerts, error shapes, status-page or expiry
     signals, and deploys. It does **not** state the published root cause.
   - After a score is seen, do **not** edit `expected.yaml` or the bundle
     to chase a better score. Wrong-side cases become later regression
     work (synthetic fixtures), not quiet label edits.
   - `UNKNOWN` is abstained, never “correct”.

3. **Held-out set.** Cases under `heldout/` are never used to tune
   thresholds or verdict rules. A threshold change motivated by the
   train scorecard is re-scored on held-out before it is accepted
   (PLAN §5c).

4. **Identity and citation.** Telemetry uses invented shop, service and
   provider names. `expected.yaml` cites a real public postmortem URL as
   the **label source** (published cause). Summarize facts; do not paste
   long copyrighted prose into the repo.

5. **No gold assert in CI.** `score.sh` records the scorecard. CI may
   check that bundles decode and replay without error; it must not fail
   the build when a train case abstains or is wrong-side. That keeps the
   scorecard honest.

## Consequences

- The second v0.3 scorecard source can grow without a live lab.
- First train cases favour `EXTERNAL` (dependency with a status page;
  expiry), which the OpenTelemetry Demo barely covers.
- Integrators update [PLAN.md](../PLAN.md) when merging: point “Next up”
  at filling train/held-out toward the ≥20-incident, two-source exit.

## Alternatives considered

- **Put postmortem bundles in `cmd/wasitus/testdata/bundles/`.** Rejected:
  those fixtures assert a `want` verdict in CI (ADR-0017 decision 6),
  which would punish honest `UNKNOWN` and invite tuning.
- **Synthetic scenario JSON with fake HTTP servers.** Rejected for this
  source: bundles already exercise fingerprint → start → correlate →
  verdict; postmortems are not live API recordings.
- **Two-person blind writing only.** Ideal when available; solo sealed
  labels + frozen facts are the workable substitute documented above.
