package station

import "time"

// MaxDecisions is how many past decisions the station remembers.
const MaxDecisions = 8

// Decision is one thing the operator decided, and that was carried out. The
// page shows the last few, so the operator sees that a click worked and
// what was decided a minute ago.
//
// It is kept in memory only: after a restart the list is empty. The lasting
// record of every step is the platform's audit trail, not this.
type Decision struct {
	At          time.Time
	Kind        string // write, read or discard
	Outcome     string // "done" or "rejected"
	PackageID   string
	StrandCount int
	ErrorRate   float64 // a read that was done: the share of letters misread
	Reason      string  // a rejection: the operator's reason
}

// record adds a decision at the front of the list and drops the oldest ones.
func (s *Station) record(d Decision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// GO: append to a one-element slice puts d first. The result is cut to
	// MaxDecisions; the dropped entries are then no longer referenced.
	s.decisions = append([]Decision{d}, s.decisions...)
	if len(s.decisions) > MaxDecisions {
		s.decisions = s.decisions[:MaxDecisions]
	}
}

// Decisions returns a copy of the remembered decisions, newest first.
func (s *Station) Decisions() []Decision {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Decision(nil), s.decisions...)
}
