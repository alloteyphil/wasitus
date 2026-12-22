// Package bundle is the evidence bundle (ADR-0017): one redacted file with
// what a verdict used, which replays to the same verdict.
//
// For now it names the event attributes the analysis reads, and how a bundle
// stores each. Any other event attribute is dropped from a bundle. A test
// reads the analysis code and fails when it reads an event attribute this
// list does not name, so a new verdict input cannot be lost on replay
// unnoticed.
//
// bundle imports collector and analysis packages (statuspage, correlate);
// they must never import bundle, or the build has an import cycle. Only
// cmd/wasitus does.
package bundle

import (
	"github.com/alloteyphil/wasitus/internal/collector/statuspage"
	"github.com/alloteyphil/wasitus/internal/correlate"
)

// AttrKind says how a bundle stores an event attribute.
type AttrKind int

const (
	// Structural attributes are stored as they are. The analysis uses them
	// as keys, enums or numbers, and redaction can corrupt them: a SigNoz
	// alert fingerprint is a decimal uint64, and about 5% of them pass the
	// Luhn check and would become "[card]", merging alert series.
	Structural AttrKind = iota + 1
	// FreeText attributes are written by people and are redacted before
	// they are written.
	FreeText
)

// String returns the kind's name.
func (k AttrKind) String() string {
	switch k {
	case Structural:
		return "structural"
	case FreeText:
		return "free text"
	}
	return "unknown"
}

// EventAttrs are the event attributes a bundle keeps (ADR-0017 decisions 3
// and 4): every one the analysis reads, and the alert attributes the ADR
// keeps with them.
var EventAttrs = map[string]AttrKind{
	// Alerts (SigNoz, Prometheus). The incident start keys alerts on
	// (source, rule_name, fingerprint) and reads their state.
	"state":       Structural,
	"fingerprint": Structural,
	"rule_id":     Structural,
	"alert_type":  Structural,
	"value":       Structural,
	"rule_name":   FreeText,

	// Changes: the change type weighs a candidate.
	correlate.AttrChangeType: Structural,
	// A change that never reached production; the reason names a branch or an
	// environment.
	correlate.AttrNotLive: FreeText,
	// A failed production deployment; the value is GitHub's state.
	correlate.AttrFailedDeploy: Structural,

	// Status-page incidents (ADR-0013).
	statuspage.AttrRelevant: Structural,
	statuspage.AttrHosts:    Structural,
	statuspage.AttrProvider: Structural,
	statuspage.AttrImpact:   Structural,
	statuspage.AttrIncident: FreeText,
}
