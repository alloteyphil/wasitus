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
   They stay on the timeline, `correlate.Rank` skips them, and the evidence of
   every verdict says how many made within the lookback, at or before the first
   symptom, were left out.
   - A deployment is not live when its state is `pending`, `queued` or
     `waiting` (for an approval), or when its environment is not production.
     `sources.github.environments` lists the environments that count. Without
     it, every environment counts except those GitHub marks as transient and
     those with a non-production word in the name (staging, dev, test, qa,
     uat, sandbox, preview, review, preprod, non-prod and their other forms).
   - A deployment counts from its first `in_progress` status, not from when it
     was created: it may have waited for an approval in between. The `success`
     status is not used, because errors can start while a rollout is still
     running. Without an `in_progress` status, the creation time stands. One
     created up to 24 hours before the lookback is found if it started inside.
   - A merge is not live when its base is not the repository's default branch
     or one of `sources.github.branches`.
   - When GitHub does not say (no status, no base branch), the change counts.
   - A production deployment whose state is `failure` or `error` may have gone
     live before a later step failed, so it is neither live nor "not live". The
     attribute `failed_deploy` marks it. It is never blamed, but it is scored
     like a candidate and, if made within the lookback, at or before the first
     symptom, named on every verdict. (Any change made after it, live or not,
     is a late change: counted only when no change is a candidate.) When it
     scores at least 0.6 and no other change scores higher, `code` and
     `AccessDenied` errors give UNKNOWN: blaming the other change would be a
     guess. When another change does score higher, that one is blamed, at most
     at medium.
2. **A first-label match needs a private name.** `wallet-service.payments`,
   `*.svc`, `*.svc.<cluster domain>` and names ending in `.local`,
   `.internal`, `.consul`, `.lan` or `.localdomain` are ours when the first
   label is one of our names. Public names are not: those with three or more
   labels and no such ending, and two labels under `com`, `net`, `org`, `edu`,
   `gov`, `mil`, `info`, `biz`, `io`, `co` or `ai`. Any other two-label name is
   read as a Kubernetes service and namespace, also `wallet-service.app`.
3. **Plain expiry and rate-limit words need a third party or corroboration**
   (ADR-0010): the new rules `expiry-words-relayed` and `limit-words-relayed`.
   Provider codes in a message (`ExpiredToken`, `ThrottlingException`, ...) do
   not.
4. **Exception types are matched for provider codes.** Names our own code and
   frameworks also use (`AccessDeniedException` in Spring and Java,
   `SizeLimitExceededException`, `ExpiredTokenError`,
   `TooManyRequestsException`, `ThrottlingException`) count only bare or in an
   AWS SDK's package.
5. **A service without a full baseline is left out of the surge share.** Its
   expected count is unknown, not zero.
6. **Truncated error samples cap confidence at medium**, and the evidence says
   so. The SigNoz client now splits time ranges level by level, so what it
   reads before its request budget runs out covers the whole window. A page
   over the size limit is split too, instead of failing. The errors before the window
   may be truncated as well: that is not a failed read, and it caps confidence
   only when traffic spiked, the one time their mix is compared.
7. **One slow request is not the end of the run.** Only the run's own deadline
   stops a collector or drops a source.
8. **A failed read of the errors before the window decides nothing.** What was
   read before the failure can come from any part of the lookback, so it is
   not used as the error mix. When traffic spiked and that mix is all the
   surge rule lacks, steady errors that grew with the traffic look the same as
   errors a change caused: a verdict that would blame a change is UNKNOWN.

## Alternatives

- **Lower the weight of staging and failed deployments.** Rejected: time and
  service alone reach 0.8, over the 0.6 threshold, so they would still be
  blamed.
- **UNKNOWN for truncated samples.** Rejected: the largest incidents would
  never get a verdict. With even coverage the class shares are a fair guide,
  though a dense minute counts for less than it should; hence the cap.
- **Treat a failed production deployment as not live.** This was the first
  version. It dropped the likely cause without a word and blamed an older
  change instead (review of PR 98).
- **The public suffix list** to tell public names from private ones. Rejected:
  a new dependency for one check, and it would be wrong here: `app`, `dev`,
  `test` and `qa` are common namespaces, and most are top-level domains too.

- **Use the part of the error mix that was read when the query failed.**
  Rejected: it could confirm a surge and clear our own deploy. Ignoring it
  without the UNKNOWN rule was tried too, and blamed the deploy for a real
  surge (review of PR 108).

## Consequences

- **One failed query during a surge can cost a verdict** that would have been
  right. The evidence says why; running again may read everything. When a
  provider's steady errors grew with the traffic, the verdict names that
  provider or account instead of traffic: still EXTERNAL, at most medium.
- **A failed deployment that broke production halfway is not blamed.** The
  verdict is then UNKNOWN and names the deployment, for a person to check.
- **A provider that shares a two-label name with our service** under an ending
  not listed in decision 2 (our `mockpay` calling `mockpay.dev`) counts as ours.
- An exception name of our own that a message repeats
  (`com.example.ExpiredTokenException: ...` as text) still counts as a provider
  code. A user rule can override it.
- **Teams that release from other branches or oddly named environments** must
  set `branches` or `environments`.
- **Our services under a public domain** (`wallet-service.example.com`) are no
  longer ours by themselves. List the domain in `internal_hosts`.
- A provider's "token has expired" that reaches us only as text, with no
  client span or address, now counts as `code`. A user rule can override it.
- An evidence bundle written after a truncated read has `"truncated": true` on
  that query, which older builds refuse to read. A bundle can also hold the
  change attributes `not_live` and `failed_deploy`. Older builds ignore them, so
  they may blame a staging or failed deployment on replay: replay a bundle with
  the build that wrote it, or a newer one.
- All 20 postmortem bundles replay to the same verdict and confidence as
  before. The OpenTelemetry Demo bench was not re-run: it needs the recorded
  telemetry.
