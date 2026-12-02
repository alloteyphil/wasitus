# OpenTelemetry Demo bench: scorecard

wasitus wasitus 0.0.0-dev, OpenTelemetry Demo 3.1.0, scored 2026-12-02T20:04Z.
Window per run: flag on − 15 min to flag off + 5 min.

| run | expected | config | verdict | score |
|---|---|---|---|---|
| payment-failure | OUR_SIDE | with-changes | UNKNOWN (low) | abstained |
| payment-failure | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| payment-unreachable | OUR_SIDE | with-changes | UNKNOWN (low) | abstained |
| payment-unreachable | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| product-catalog-failure | OUR_SIDE | with-changes | EXTERNAL/dependency (high) | wrong-side |
| product-catalog-failure | OUR_SIDE | no-changes | EXTERNAL/dependency (high) | wrong-side |
| ad-failure | OUR_SIDE | with-changes | UNKNOWN (low) | abstained |
| ad-failure | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| catalog-lock-contention | OUR_SIDE | with-changes | UNKNOWN (low) | abstained |
| catalog-lock-contention | OUR_SIDE | no-changes | UNKNOWN (low) | abstained |
| homepage-flood | EXTERNAL/traffic | with-changes | EXTERNAL/dependency (high) | wrong-cause |
| homepage-flood | EXTERNAL/traffic | no-changes | EXTERNAL/dependency (high) | wrong-cause |
