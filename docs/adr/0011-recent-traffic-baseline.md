# ADR-0011: Fall back to a recent traffic baseline

Date: 1 Dec 2026 · Status: accepted

## Context

A traffic surge (`EXTERNAL / traffic`) is called by comparing the window's
requests with the median for the same time of day over the previous 7 days,
needing data on at least 3 of them. That baseline respects daily patterns, but
it needs days of history. A new service, a service that was renamed, or a
freshly started demo lab has none, so a 10x surge came out `UNKNOWN` ("too
little history"). S6 could not be shown on the lab without leaving it running
for 3 days.

## Decision

1. When some window bucket has no daily baseline, `traffic.Analyze` falls back
   to the `RecentWindow` (default 2h) just before the window: every window
   bucket expects the median bucket of that period. It applies only if that
   period has at least `MinRecentHistory` (default 1h) of data. Setting
   `RecentWindow` to 0 turns the fallback off.
2. The result sets `RecentBaseline`, and its reason says which baseline was
   used: "requests 10x the median of the 2h before the window (not enough
   daily history)".
3. The verdict never gives high confidence on a recent baseline.
4. When neither baseline is possible, the reason now says both: why the daily
   one failed and how much recent history there was.

No new query: the baseline fetch already covers the 7 days before the window,
which includes the last 2 hours.

## Consequences

- S6 works on a fresh lab after about an hour of traffic, at medium
  confidence; new services get surge detection the same day.
- A recent baseline ignores time of day. A normal morning ramp can look like a
  surge if it triples traffic within two hours; the medium cap and the
  evidence line make that visible. The daily baseline is still preferred
  whenever it exists.
- A surge that began before the window also raises the recent baseline, so the
  fallback under-calls rather than over-calls.
