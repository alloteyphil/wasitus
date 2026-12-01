# ADR-0009: Publish a Homebrew formula from GoReleaser (not a cask)

Date: 1 Dec 2026 · Status: accepted

## Context

v0.1.0 and v0.1.1 shipped a Homebrew formula in the tap
`alloteyphil/homebrew-wasitus`, but the formula was written and updated by hand.
GoReleaser did not touch it, so after v0.1.1 `brew upgrade` kept installing
0.1.0 until the formula was edited manually. That step is easy to forget.

GoReleaser can publish to the tap on every release in two ways:

- `brews` writes a **formula**. Deprecated since GoReleaser v2.10, but
  deprecated options are only removed in a major version, so it works for all
  of v2.
- `homebrew_casks` writes a **cask**, the recommended replacement.

wasitus binaries are not signed or notarised by Apple. A cask download keeps
macOS's quarantine flag, so Gatekeeper blocks the binary ("damaged and cannot
be opened") unless the cask strips the flag with `xattr` during install.
GoReleaser documents that workaround, and also warns that it bypasses Apple's
check and may stop working in a future macOS. Formulas do not hit this. Cask
support on Linux is not clearly documented, while the formula already covers
Linux on amd64 and arm64.

## Decision

1. Generate the existing formula with `brews` on every non-pre-release tag.
   Same name, same tap, same `Formula/wasitus.rb` path, so current
   `brew install alloteyphil/wasitus/wasitus` users upgrade with no migration.
2. The release workflow writes to the tap with a fine-grained token limited to
   that one repo (`HOMEBREW_TAP_TOKEN`, Contents: read and write). The run's own
   `GITHUB_TOKEN` cannot write to another repo.
3. The release job checks for that secret before the tests and before
   GoReleaser, so a missing or expired token stops the release before anything
   is published, instead of leaving a GitHub Release without a formula.
4. `release.yml` keeps GoReleaser pinned to `~> v2`.

## Consequences

- One more secret to rotate when it expires; the release fails loudly at the
  first step when it does.
- GoReleaser prints a deprecation warning for `brews`, and `goreleaser check`
  exits non-zero because of it (CI does not run `check`; the release dry run
  builds and passes). Accepted for v2.
- Revisit when either happens: GoReleaser v3 drops `brews`, or wasitus gets
  signed and notarised macOS binaries. Then move to `homebrew_casks` with a
  `tap_migrations.json` entry in the tap so formula users move over on
  `brew upgrade`.
