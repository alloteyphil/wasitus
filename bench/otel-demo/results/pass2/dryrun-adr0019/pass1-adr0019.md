# OpenTelemetry Demo bench: scorecard

wasitus 0.0.0-dev (built from commit fd44d8c+dirty), OpenTelemetry Demo 3.1.0, scored 2026-12-05T05:35Z.
Window per run: flag on − 15 min to flag off + 5 min.

Signal: the flag's own symptom (expected.yaml, signal); a run without it is not scored.
Mixed: a demo container started inside the window (run.sh flags records starts).

| run | expected | config | signal | verdict | score |
|---|---|---|---|---|---|
| payment-failure | OUR_SIDE | with-changes | yes: 15 errors while on, 1 in the 15 min before | UNKNOWN (low) | abstained |
| payment-failure | OUR_SIDE | no-changes | yes: 15 errors while on, 1 in the 15 min before | UNKNOWN (low) | abstained |
| payment-unreachable | OUR_SIDE | with-changes | yes: 56 errors while on, 0 in the 15 min before | OUR_SIDE/change (medium) | correct |
| payment-unreachable | OUR_SIDE | no-changes | yes: 56 errors while on, 0 in the 15 min before | UNKNOWN (low) | abstained |
| product-catalog-failure | OUR_SIDE | both | no: 0 errors while on, 0 in the 15 min before | not run | no signal |
| ad-failure | OUR_SIDE | with-changes | yes: 16 errors while on, 1 in the 15 min before | OUR_SIDE/change (medium) | correct |
| ad-failure | OUR_SIDE | no-changes | yes: 16 errors while on, 1 in the 15 min before | UNKNOWN (low) | abstained |
| catalog-lock-contention | OUR_SIDE | with-changes | yes: Server p95 32074 ms while on, 2296 ms before (4022 spans) | UNKNOWN (low) | abstained |
| catalog-lock-contention | OUR_SIDE | no-changes | yes: Server p95 32074 ms while on, 2296 ms before (4022 spans) | UNKNOWN (low) | abstained |
| homepage-flood | EXTERNAL/traffic | with-changes | yes: 1372 Server spans/min while on, 838 before | UNKNOWN (low) | abstained |
| homepage-flood | EXTERNAL/traffic | no-changes | yes: 1372 Server spans/min while on, 838 before | UNKNOWN (low) | abstained |
