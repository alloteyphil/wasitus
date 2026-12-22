# ADR-0022: Evidence that must not mislead

Date: 22 Dec 2026 · Status: accepted

## Context

A review of the whole codebase found inputs that could put the blame on the
wrong side, or hide the right one, without any warning:

- a GitHub deployment to staging, a failed deployment, and a pull request
  merged into a feature branch were ranked like a production deploy;
- a service called `api` made `api.stripe.com` one of our own hosts, because
  any host whose first DNS label is a service name counted as ours;
- "token has expired" and "too many requests" counted as a provider's failure
  even when our own auth or rate limiter said them;
- a provider's error code was missed when only the exception type held it;
- a service with no traffic baseline had all its requests counted as added,
  which could hide a surge elsewhere (ADR-0019 decision 3);
- when there were more errors than wasitus may read, the verdict could still
  be high confidence, from samples mostly at the window's start.

## Decision

1. **Changes that never reached production are not candidates.** The GitHub
   collector marks them with the event attribute `not_live` and its reason.
   They stay on the timeline, `correlate.Rank` skips them, and the evidence
   says how many were left out.
   - A deployment is not live when its state is `failure`, `error`, `pending`
     or `queued`, or when its environment is not production.
     `sources.github.environments` lists the environments that count. Without
     it, every environment counts except those GitHub marks as transient and
     those with a non-production word in the name (staging, dev, test, qa,
     uat, sandbox, preview, review, preprod and their short forms).
   - A merge is not live when its base is not the repository's default branch
     or one of `sources.github.branches`.
   - When GitHub does not say (no status, no base branch), the change counts.
2. **A first-label match needs a private name.** `wallet-service.payments`,
   `*.svc`, `*.svc.<cluster domain>` and names ending in `.local`,
   `.internal`, `.consul`, `.lan` or `.localdomain` are ours when the first
   label is one of our names. Public names are not.
3. **Plain expiry and rate-limit words need a third party or corroboration**
   (ADR-0010): the new rules `expiry-words-relayed` and `limit-words-relayed`.
   Provider codes (`ExpiredToken`, `ThrottlingException`, ...) do not.
4. **Exception types are matched for provider codes.** Names our own
   frameworks also use (`AccessDeniedException` in Spring and Java,
   `SizeLimitExceededException`) count only bare or in an AWS SDK's package.
5. **A service without a full baseline is left out of the surge share.** Its
   expected count is unknown, not zero.
6. **Truncated error samples cap confidence at medium**, and the evidence says
   so. The SigNoz client now splits time ranges level by level, so what it
   reads before its request budget runs out covers the whole window. A page
   over the size limit is split too, instead of failing.
7. **One slow request is not the end of the run.** Only the run's own deadline
   stops a collector or drops a source.

## Alternatives

- **Lower the weight of staging and failed deployments.** Rejected: time and
  service alone reach 0.8, over the 0.6 threshold, so they would still be
  blamed.
- **UNKNOWN for truncated samples.** Rejected: the largest incidents would
  never get a verdict. With even coverage the class shares are a fair guide,
  though a dense minute counts for less than it should; hence the cap.
- **The public suffix list** to tell public names from private ones. Rejected
  for now: a new dependency for one check. A short list of common top-level
  domains, and any two-letter one, decides names with two labels.

## Consequences

- **A failed deployment that broke production halfway is not blamed.** The
  verdict is then UNKNOWN and names the omission. Blaming a deploy that never
  ran was the more common mistake.
- **Teams that release from other branches or oddly named environments** must
  set `branches` or `environments`.
- **Our services under a public domain** (`wallet-service.example.com`) are no
  longer ours by themselves. List the domain in `internal_hosts`.
- A provider's "token has expired" that reaches us only as text, with no
  client span or address, now counts as `code`. A user rule can override it.
- An evidence bundle written after a truncated read has `"truncated": true` on
  that query, which older builds refuse to read. Other bundles are unchanged.
- All 20 postmortem bundles replay to the same verdict and confidence as
  before. The OpenTelemetry Demo bench was not re-run: it needs the recorded
  telemetry.
