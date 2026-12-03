# OpenTelemetry Demo bench: scorecard

wasitus 0.0.0-dev (built from commit 0785a81), OpenTelemetry Demo 3.1.0, scored 2026-12-03T21:40Z.
Window per run: flag on − 15 min to flag off + 5 min.

| run | expected | config | verdict | score |
|---|---|---|---|---|
| payment-failure | OUR_SIDE | with-changes | UNKNOWN (low) | abstained |
| payment-failure | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| payment-unreachable | OUR_SIDE | with-changes | OUR_SIDE/change (medium) | correct |
| payment-unreachable | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| product-catalog-failure | OUR_SIDE | with-changes | UNKNOWN (low) | abstained |
| product-catalog-failure | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| ad-failure | OUR_SIDE | with-changes | OUR_SIDE/change (medium) | correct |
| ad-failure | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| catalog-lock-contention | OUR_SIDE | with-changes | UNKNOWN (low) | abstained |
| catalog-lock-contention | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| homepage-flood | EXTERNAL/traffic | with-changes | UNKNOWN (low) | abstained |
| homepage-flood | EXTERNAL/traffic | no-changes | UNKNOWN (low) | abstained |
