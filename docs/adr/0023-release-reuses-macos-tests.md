# ADR-0023: A release accepts macOS tests that passed on main

Date: 23 Dec 2026 · Status: accepted

## Context

Pull requests skip macOS, so `release.yml` ran the tests on macOS itself before
publishing. That made every release depend on GitHub having a macOS runner free
at that moment. For v0.3.1 it did not: three attempts were each dropped after 15
minutes in the queue, and the fourth published about 1 hour 40 minutes after the
tag. Meanwhile the same commit had already passed the same tests on macOS in
`main`'s CI, within 15 minutes of the tag.

## Decision

1. `release.yml` first asks whether the macOS job of `ci.yml` passed for exactly
   the tagged commit (`scripts/macos-passed.sh`). If so, the release does not
   run those tests again.
2. Only runs on `main` count, from a push or the weekly schedule. A pull
   request's run never does. One pass is enough, even if another run on `main`
   failed for the same commit.
3. If that job is still queued or running, the release waits for it, up to 20
   minutes. Tags are often pushed seconds after a merge.
4. Anything else (failed, cancelled, no run, no reply from GitHub, waited too
   long, or the lookup job itself broke) means "not passed": the release runs
   the tests on macOS itself, as before, and publishes only if they pass.
5. The Linux tests still run in the release job every time.

## Consequences

- One macOS run is enough, from either workflow. A release can still be held up
  if neither gets a runner, and then it can take about 15 minutes longer to say
  so, because the two waits follow each other.
- `main`'s run may be older than the tag, so a change in GitHub's macOS image
  since then is not covered. The binaries are cross-compiled on Linux, so that
  image does not affect what is published.
- When merges come quickly, GitHub can drop `main`'s waiting CI run for a newer
  one. Such a commit has no result to reuse, so its release runs the tests.
- The lookup depends on the job's name. If it is renamed in `ci.yml` only, the
  release falls back to running the tests itself.
