# Held-out postmortem cases

This directory is empty on purpose in the first postmortem PR.

Cases placed here are scored like `train/`, but they **must not** be used to
tune thresholds, fingerprint rules or verdict logic (ADR-0020, PLAN §5c).
A change motivated by the train scorecard is re-scored on held-out before
it is accepted.

Add a case the same way as train: seal its row in `../expected.yaml` and
its `facts.md` first, then the `bundle.json`.
