// Package prometheus reads alert history and per-service request counts from
// any server that speaks the Prometheus HTTP API (Prometheus, Thanos, Grafana
// Mimir and Grafana Cloud, VictoriaMetrics). See ADR-0012.
//
// It is read-only: the only endpoint called is POST /api/v1/query_range (a
// form-encoded query, which Prometheus treats exactly like GET).
//
// # Traffic
//
// TrafficBuckets runs two PromQL expressions, Requests and Errors, that must
// return one series per service (named by the ServiceLabel label) holding the
// count in one bucket. "$bucket" in an expression is replaced with the bucket
// width, such as "5m". The defaults read OpenTelemetry HTTP server metrics:
//
//	sum by (job) (increase(http_server_request_duration_seconds_count[$bucket]))
//
// increase(x[5m]) evaluated at time t counts (t-5m, t], so the point at t is
// the bucket that starts at t-5m. Values are rounded to whole requests
// (increase extrapolates). A timestamp with no point is a missing bucket, not
// zero; an errors point missing where requests has one counts as 0 errors.
// Several series for one service are added together.
//
// # Alerts
//
// Prometheus records every active alert in the built-in ALERTS series, which
// Alertmanager's API cannot provide after the fact. Alerts reads
// ALERTS{alertstate="firing"} at a 1-minute step. Each run of consecutive
// points with the same labels is one alert: FIRED at its first point and
// RESOLVED one step after its last, unless it is still firing at the end of
// the window. An alert already firing when the window opens gets no FIRED
// event, because its start is not known.
//
// # Probes
//
// ProbeSuccess reads one target's probe_success history (blackbox_exporter)
// at a 1-minute step, for package probe (ADR-0015). The target is written
// into the query as a quoted string literal (ProbeQuery).
//
// Prometheus gives counts, not error messages, so this package provides no
// error samples to classify (the analysis treats that as "no error source").
package prometheus
