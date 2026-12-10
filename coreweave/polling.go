package coreweave

import "time"

// Polling controls how often resources check eventually consistent
// operations. The zero value keeps each operation's production timing.
// Local tests set Interval on their own provider instance so polling against
// a fake service finishes quickly.
type Polling struct {
	// Interval, when positive, replaces every polling interval, retry backoff
	// and confirmation delay. Timeouts are unchanged.
	Interval time.Duration
}

// IntervalOr returns Interval when it is set, and production otherwise.
func (p Polling) IntervalOr(production time.Duration) time.Duration {
	if p.Interval > 0 {
		return p.Interval
	}

	return production
}
