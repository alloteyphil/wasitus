// Package loki reads error logs from Grafana Loki, for the analysis and the
// timeline. See ADR-0024.
//
// It is read-only: the only endpoint called is GET
// /loki/api/v1/query_range, with direction=forward. The API facts below were
// checked against Loki 3.7.11 (testdata/README.md).
//
// # Query
//
// Options.Query is a LogQL log query that selects errors. The default takes
// every service's logs whose detected_level is error, critical or fatal. Loki
// 3 detects the level when it stores a log: from the OTLP severity, a level
// field, or words in the line. It can miss one (a line whose "ERROR" is
// wrapped in terminal colours has no level), and a server can turn detection
// off; then the query has to be set.
//
// # Paging
//
// Loki returns at most 5,000 entries for one request unless configured
// otherwise, and refuses a higher limit. A full page is read again as two
// halves of its time range. The start of a range is inside it and the end is
// not, so the halves share no entry. A server that allows fewer is asked once
// more, for 1,000. After 50 requests the samples read so far, spread over the
// whole window, are returned with collector.ErrTruncated.
//
// # Fields
//
// Loki returns OTLP attributes and structured metadata as labels, with every
// character a label cannot hold turned into an underscore: exception.message
// is exception_message. A line that is one JSON object is read the same way
// ({"peer":{"service":"x"}} is peer_service), so a query needs no "| json".
// The message is the line, or a JSON line's msg or message, followed by the
// first of exception_message, error, error_message, err and err_message that
// it does not already hold.
//
// # What logs cannot show
//
// Every sample is a log, so Client is a collector.LogsOnlySource and the
// verdict claims less. Options.PeerField names the field that holds who a
// failed call went to. It becomes ErrorSample.Peer, which fingerprinting uses
// only when the message names no host. It has no default: server.address is
// our own address on an inbound request, and guessing would blame a provider
// for our failures.
package loki
