# OpenTelemetry Demo bench: scorecard

wasitus 0.0.0-dev (built from commit fd44d8c+dirty), OpenTelemetry Demo 3.1.0, scored 2026-12-05T05:35Z.
Window per run: flag on − 15 min to flag off + 5 min.

Signal: the flag's own symptom (expected.yaml, signal); a run without it is not scored.
Mixed: a demo container started inside the window (run.sh flags records starts).

| run | expected | config | signal | verdict | score |
|---|---|---|---|---|---|
| ad-failure.r1 | OUR_SIDE | with-changes | yes: 18 errors while on, 1 in the 15 min before | OUR_SIDE/change (medium) | correct |
| ad-failure.r1 | OUR_SIDE | no-changes | yes: 18 errors while on, 1 in the 15 min before | UNKNOWN (low) | abstained |
| payment-failure.r1 | OUR_SIDE | with-changes | yes: 81 errors while on, 1 in the 15 min before | OUR_SIDE/change (medium) | correct |
| payment-failure.r1 | OUR_SIDE | no-changes | yes: 81 errors while on, 1 in the 15 min before | UNKNOWN (low) | abstained |
| catalog-lock-contention.r1 | OUR_SIDE | with-changes | yes: Server p95 27818 ms while on, 8 ms before (2154 spans) | UNKNOWN (low) | abstained |
| catalog-lock-contention.r1 | OUR_SIDE | no-changes | yes: Server p95 27818 ms while on, 8 ms before (2154 spans) | UNKNOWN (low) | abstained |
| payment-unreachable.r1 | OUR_SIDE | with-changes | yes: 150 errors while on, 0 in the 15 min before | OUR_SIDE/change (medium) | correct |
| payment-unreachable.r1 | OUR_SIDE | no-changes | yes: 150 errors while on, 0 in the 15 min before | UNKNOWN (low) | abstained |
| homepage-flood.r1 | EXTERNAL/traffic | with-changes | yes: 2077 Server spans/min while on, 138 before | EXTERNAL/traffic (medium) | correct |
| homepage-flood.r1 | EXTERNAL/traffic | no-changes | yes: 2077 Server spans/min while on, 138 before | EXTERNAL/traffic (medium) | correct |
| product-catalog-failure.r1 | OUR_SIDE | with-changes | yes: 115 errors while on, 0 in the 15 min before | OUR_SIDE/change (medium) | correct |
| product-catalog-failure.r1 | OUR_SIDE | no-changes | yes: 115 errors while on, 0 in the 15 min before | UNKNOWN (low) | abstained |
| homepage-flood.r2 | EXTERNAL/traffic | with-changes | yes: 1945 Server spans/min while on, 82 before | UNKNOWN (low) | abstained |
| homepage-flood.r2 | EXTERNAL/traffic | no-changes | yes: 1945 Server spans/min while on, 82 before | UNKNOWN (low) | abstained |
| product-catalog-failure.r2 | OUR_SIDE | with-changes | yes: 109 errors while on, 0 in the 15 min before | OUR_SIDE/change (medium) | correct |
| product-catalog-failure.r2 | OUR_SIDE | no-changes | yes: 109 errors while on, 0 in the 15 min before | UNKNOWN (low) | abstained |
| catalog-lock-contention.r2 | OUR_SIDE | with-changes | yes: Server p95 26708 ms while on, 8 ms before (2276 spans) | UNKNOWN (low) | abstained |
| catalog-lock-contention.r2 | OUR_SIDE | no-changes | yes: Server p95 26708 ms while on, 8 ms before (2276 spans) | UNKNOWN (low) | abstained |
| payment-failure.r2 | OUR_SIDE | with-changes | yes: 83 errors while on, 1 in the 15 min before | OUR_SIDE/change (medium) | correct |
| payment-failure.r2 | OUR_SIDE | no-changes | yes: 83 errors while on, 1 in the 15 min before | UNKNOWN (low) | abstained |
| ad-failure.r2 | OUR_SIDE | both | no: 8 errors while on, 1 in the 15 min before | not run | no signal |
| payment-unreachable.r2 | OUR_SIDE | with-changes | yes: 144 errors while on, 0 in the 15 min before | OUR_SIDE/change (medium) | correct |
| payment-unreachable.r2 | OUR_SIDE | no-changes | yes: 144 errors while on, 0 in the 15 min before | UNKNOWN (low) | abstained |
