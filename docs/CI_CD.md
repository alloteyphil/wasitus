# CI/CD in this repo

How the GitHub Actions setup works, written while learning it. Every workflow
file is commented line by line; this page shows how the pieces fit together and
how to try each one.

- **CI** (continuous integration): every change is checked automatically before
  it reaches `main`.
- **CD** (continuous delivery): releasing is one command; the pipeline builds,
  tests and publishes.

## The pipeline

```mermaid
flowchart LR
  PR[Pull request] --> CI
  MAIN[Push to main] --> CI
  TAG["Push tag v*"] --> REL
  BOT[Dependabot, weekly] -->|opens| PR

  subgraph CI[ci.yml]
    direction TB
    checks[format, tidy, vet, build]
    test["test: Linux, Windows (+ macOS on main)"]
    lint[golangci-lint]
    wf[lint workflows]
    dry[release dry run]
    checks --> dry
    test --> dry
  end

  subgraph REL[release.yml]
    direction TB
    t2["tests: macOS (or main's result), then Linux"] --> gr[GoReleaser] --> ghr[GitHub Release]
    gr --> tap[Homebrew formula in homebrew-wasitus]
  end
```

| File | Runs when | Does |
|---|---|---|
| `.github/workflows/ci.yml` | every pull request, every push to `main`, Mondays | checks, tests (Linux and Windows; macOS too on `main` and Mondays), coverage floor, lint, lab checks, vulnerability scan, release dry run, then `ci ok` |
| `.github/workflows/release.yml` | a tag starting with `v` is pushed | checks that macOS tests passed on `main` or runs them, tests on Linux, then publishes a GitHub Release with binaries |
| `.goreleaser.yaml` | used by both workflows | how to build, package and describe a release |
| `.github/dependabot.yml` | weekly | opens PRs that update Actions and Go modules |
| `Makefile` | `make check`, before every push | the same checks as CI, on your machine |
| `scripts/pr-green.sh` | before every merge | says whether a PR is safe to merge, strictly |
| `scripts/macos-passed.sh` | used by `release.yml` | says whether `main`'s CI passed the macOS tests for a commit |

## The rules that protect `main`

Code reaches `main` only through a pull request, and only when all of these hold:

| Rule | Enforced by |
|---|---|
| Formatted, tidy, vetted, builds | `checks` job |
| Tests pass on Linux and Windows, in random order, with the race detector (macOS runs after merge, see below) | `test` job |
| Tool coverage at least 85% | `test` job, `scripts/coverage-floor.sh` |
| golangci-lint clean, for the tool and the lab | `lint`, `demo` jobs |
| No known vulnerability in code we call | `vulncheck` job (`govulncheck`) |
| Workflows are valid, the release still builds | `workflows`, `release-dry-run` jobs |
| All of the above passed | `ci ok`, the one check GitHub requires |
| No leaked secrets | GitGuardian, also required |
| The branch includes the latest `main` | branch protection ("up to date") |
| Someone other than the author reviewed it | merge rule in CLAUDE.md |

Why a single `ci ok` job: GitHub can require specific checks before merging, but
a required check that is *skipped* counts as passed. `ci ok` runs with
`if: always()` and fails unless every job it depends on succeeded, so one
required check covers everything, and adding a job never weakens the rule.

Why `scripts/pr-green.sh`: on PR #4 a merge script read "no output" as "no
failures" and merged a PR with a failing lint job. The script now demands a
positive answer: check results exist, the required ones are present, every one
passed, and GitHub reports the PR as mergeable and up to date.

## Concepts, and where each one is used

| Concept | What it means | Where to look |
|---|---|---|
| Workflow | A YAML file in `.github/workflows/` | `ci.yml`, `release.yml` |
| Trigger (`on`) | The event that starts a workflow | `pull_request`; `push` to `main`; `push` of a `v*` tag |
| Job | Steps that run together on one fresh machine; jobs run in parallel | `checks`, `test`, `lint`, ... |
| Runner | The machine a job runs on | `runs-on: ubuntu-latest` |
| Step | One shell command (`run`) or one Action (`uses`) | every job |
| Action | A reusable step someone published, pinned by version | `actions/checkout@v7` |
| Matrix | Run one job once per value | `test` runs on three OSes |
| `needs` | Make a job wait until other jobs pass | `release-dry-run` needs `checks` and `test` |
| `if` | Run a step only when a condition is true | race detector skipped on Windows |
| Contexts | Values available in `${{ }}` expressions | `matrix.os`, `runner.os`, `github.ref` |
| Permissions | What the run's token may do | read-only in CI; write only in the release job |
| `GITHUB_TOKEN` | A token made for each run that expires when the run ends | `release.yml` |
| Concurrency | Cancel an older run when a newer push arrives | `ci.yml` |
| Cache | Reuse downloads and builds between runs | done by `actions/setup-go` |
| Artifact | A file kept after the machine is thrown away | `coverage`, `binaries` |
| Step summary | Markdown shown on the run's page | the coverage line |
| Dependabot | A bot that opens dependency-update PRs | `.github/dependabot.yml` |

About pinning: `@v7` follows the latest v7 release of an Action, which is
convenient but trusts the Action's owner. The stricter option is pinning a full
commit SHA (`actions/checkout@<40-character sha>`); Dependabot can keep either
kind up to date.

## Try it yourself

1. **Watch a run.** Open a pull request and go to its **Checks** tab, or the
   repo's **Actions** tab. Click a job to see each step's log.
2. **Break something on purpose.** On a scratch branch, mis-indent a Go file
   and push. The `checks` job fails at "Check formatting". Run `gofmt -w .`, push
   again and watch it turn green.
3. **Download an artifact.** On a finished run's summary page, scroll to
   **Artifacts** and download `binaries`. Unpack the `darwin_arm64` archive and
   run `./wasitus version`. macOS blocks unsigned downloads; allow it with
   `xattr -d com.apple.quarantine wasitus`.
4. **Re-run a job.** Use "Re-run failed jobs" on a run's page. Handy when a
   step failed because of the network rather than the code.
5. **Cut a release.** On an up-to-date `main`:

   ```
   git tag v0.0.1
   git push origin v0.0.1
   ```

   Watch `release` in the **Actions** tab, then open **Releases**. To remove a
   practice release: `gh release delete v0.0.1 --cleanup-tag --yes` and
   `git tag -d v0.0.1`. While the repo is private, releases are visible only to
   people with access.

   The same run commits the new formula to the tap repo
   `alloteyphil/homebrew-wasitus` (pre-releases are skipped), so
   `brew upgrade wasitus` picks it up. That needs the repo secret
   `HOMEBREW_TAP_TOKEN`; the release stops before publishing if it is missing.
   To create it: GitHub → Settings → Developer settings → Fine-grained tokens →
   new token, repository access **only** `homebrew-wasitus`, permission
   **Contents: Read and write**, an expiry date you will notice. Then
   `gh secret set HOMEBREW_TAP_TOKEN -R alloteyphil/wasitus` and paste it.
   When it expires, the release fails at that first step; make a new one.

## Run the same checks locally

```
gofmt -l .                              # lists files that need formatting
go mod tidy -diff
go vet ./...
go test -race ./...
golangci-lint run                       # brew install golangci-lint
goreleaser release --snapshot --clean   # brew install goreleaser; output in dist/
```

## What the Windows tests caught

The first run of the three-OS matrix (PR #2) passed on Linux and failed on
Windows with four tests:

- **Line endings.** Git on Windows checks text files out with CRLF line
  endings. The three golden-file tests compare output byte for byte, so the
  expected files no longer matched. Fix: `.gitattributes` keeps LF on every OS.
- **What "absolute path" means.** `/abs/changes.yaml` is absolute on Linux and
  macOS, but Windows needs a drive letter, so the config treated it as relative
  and produced `\ignored\abs\changes.yaml`. Fix: the test builds its path with
  `t.TempDir()`, which is absolute everywhere.

Neither bug would have shown up on a Mac. That is the point of a matrix.

## Why pull requests skip macOS

Since 3 Dec 2026, pull requests run the tests on Linux and Windows only;
pushes to `main` and the Monday run add macOS. On GitHub's hosted runners
the macOS job waited 5–10 minutes to start, while its tests took under a
minute, and 2 of 8 timed runs were cancelled after 15 minutes without ever
getting a machine (fixed only by re-running). Because a pull request must be
up to date with `main`, every merge made the next pull request wait again.
Without macOS a full run takes about 1.5 minutes.

The cost is small: wasitus has no macOS-only code (no OS build tags or
`runtime.GOOS` checks), the Windows job still catches path and line-ending
bugs, and the release builds macOS binaries by cross-compiling. A Mac-only
break shows on the next push to `main`. If the `main` run fails on macOS, fix
it in a pull request as for any red `main`.

## How a release gets its macOS tests

A release publishes only a commit that passed the tests on macOS. `release.yml`
first looks for that result in `main`'s CI for the tagged commit, waiting up to
20 minutes if the job is still queued or running. If it passed, the release
goes straight on. Otherwise `release.yml` runs the tests on macOS itself and
publishes only if they pass ([ADR-0023](adr/0023-release-reuses-macos-tests.md)).

If a release still fails because no macOS runner was free ("The job was not
acquired by Runner of type hosted"), nothing was published and the tag is fine.
Either:

- re-run the release's macOS job: `gh run rerun RELEASE_RUN_ID --failed`; or
- re-run `main`'s failed CI with `gh run rerun CI_RUN_ID --failed`, and once it
  passes, re-run the whole release with `gh run rerun RELEASE_RUN_ID`. Leave out
  `--failed` here: with it, GitHub keeps the first answer about `main`.
