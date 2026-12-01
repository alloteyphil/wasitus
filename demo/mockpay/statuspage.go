package main

import (
	"fmt"
	"net/http"
	"time"
)

// mockpay's public status page, in Atlassian Statuspage's format, so wasitus
// can read it with sources.status_pages (ADR-0013):
//
//	GET /status/api/v2/incidents.json
//
// Like a real provider, mockpay declares an incident only for problems that
// hit every customer: an outage, slowness, a broken certificate. A suspended
// account or a customer's rate limit never appears on a status page, so
// those modes declare nothing.

// incidentFor is what mockpay declares on entering a mode, if anything.
var incidentFor = map[Mode]struct{ name, impact string }{
	ModeOutage:  {"Payments API unavailable", "major"},
	ModeSlow:    {"Elevated payment latency", "minor"},
	ModeBadCert: {"HTTPS certificate problem on the Payments API", "major"},
}

// maxIncidents is how many incidents the page lists, as Statuspage does.
const maxIncidents = 50

type spComponent struct {
	Name string `json:"name"`
}

type spIncident struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Status     string        `json:"status"` // investigating or resolved
	Impact     string        `json:"impact"`
	CreatedAt  time.Time     `json:"created_at"`
	StartedAt  time.Time     `json:"started_at"`
	ResolvedAt *time.Time    `json:"resolved_at"`
	Components []spComponent `json:"components"`
}

// declare updates the status page for a mode change. Call it with s.mu held.
// Any open incident is resolved; entering a mode in incidentFor opens a new one.
func (s *Server) declare(mode Mode, now time.Time) {
	now = now.UTC()
	if n := len(s.incidents); n > 0 && s.incidents[0].ResolvedAt == nil {
		s.incidents[0].ResolvedAt = &now
		s.incidents[0].Status = "resolved"
	}
	spec, ok := incidentFor[mode]
	if !ok {
		return
	}
	s.incidentSeq++
	in := spIncident{
		ID:         fmt.Sprintf("mockpay-%d", s.incidentSeq),
		Name:       spec.name,
		Status:     "investigating",
		Impact:     spec.impact,
		CreatedAt:  now,
		StartedAt:  now,
		Components: []spComponent{{Name: "Payments API"}},
	}
	s.incidents = append([]spIncident{in}, s.incidents...) // newest first
	if len(s.incidents) > maxIncidents {
		s.incidents = s.incidents[:maxIncidents]
	}
}

func (s *Server) statusIncidents(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	list := make([]spIncident, len(s.incidents))
	copy(list, s.incidents)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"page":      map[string]string{"id": "mockpay", "name": "mockpay"},
		"incidents": list,
	})
}
