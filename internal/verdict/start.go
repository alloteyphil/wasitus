package verdict

import (
	"fmt"
	"slices"
	"time"

	"github.com/alloteyphil/wasitus/internal/correlate"
)

// StartInfo is how the incident start was set (ADR-0016 and ADR-0018).
type StartInfo struct {
	// At is the start used.
	At time.Time
	// Moved is true when At is later than the start before ADR-0016 (every
	// symptom event and every error group over the share).
	Moved bool
	// OngoingGroups counts window error groups that were already happening
	// through the lookback and set no start.
	OngoingGroups int
	// RisingGroups counts groups that were already happening but more than
	// doubled in the window, so they set a start where they did.
	RisingGroups int
	// IgnoredSymptoms counts symptom events in the window that are not fired
	// alerts (resolved or no-data alerts, error summaries), which never set
	// a start.
	IgnoredSymptoms int
	// NoBurstGroups counts error groups whose first error is before At but
	// that set no start there, because their errors never came 5 in 5
	// minutes before it (ADR-0018).
	NoBurstGroups int
	// MovedChanges are the changes that came after the start before
	// ADR-0016 but not after At: candidates only because the start moved
	// later, so a verdict blaming one is at most medium (rule 7).
	MovedChanges []ChangeRef
}

// ChangeRef identifies a change as rankChanges keys it.
type ChangeRef struct {
	Source string
	ID     string
}

// movedChange reports whether c is a candidate only because the start moved
// later.
func (s StartInfo) movedChange(c correlate.Candidate) bool {
	return slices.Contains(s.MovedChanges, ChangeRef{Source: c.Change.Source, ID: c.Change.ID})
}

// withStart adds the start's evidence to r (ADR-0016 rule 7): the error
// groups that were already happening and set no start, or, when only rule 0
// moved the start, the symptom events that were not used. It never changes
// the verdict; the cap is applied where a change is blamed.
func withStart(r Result, in Input) Result {
	s := in.Start
	at := s.At.UTC().Format("2006-01-02 15:04")
	if s.OngoingGroups > 0 {
		r.Evidence = append(r.Evidence, fmt.Sprintf(
			"%d error group(s) were already happening through the lookback and do not set the incident start (start used: %s UTC)",
			s.OngoingGroups, at))
	}
	if s.RisingGroups > 0 {
		r.Evidence = append(r.Evidence, fmt.Sprintf(
			"%d error group(s) were already happening through the lookback and set the incident start only where they more than doubled (start used: %s UTC)",
			s.RisingGroups, at))
	}
	if s.NoBurstGroups > 0 {
		r.Evidence = append(r.Evidence, fmt.Sprintf(
			"%d error group(s) had no burst (5 errors in 5 minutes) before the start used and did not set it (ADR-0018; start used: %s UTC)",
			s.NoBurstGroups, at))
	}
	// Only when rule 0 alone moved the start, so the line does not repeat
	// a reason given above.
	if s.Moved && s.IgnoredSymptoms > 0 && s.OngoingGroups == 0 && s.RisingGroups == 0 && s.NoBurstGroups == 0 {
		r.Evidence = append(r.Evidence, fmt.Sprintf(
			"%d symptom event(s) that are not fired alerts (resolved or no-data alerts, error summaries) were not used as the incident start (start used: %s UTC)",
			s.IgnoredSymptoms, at))
	}
	return r
}
