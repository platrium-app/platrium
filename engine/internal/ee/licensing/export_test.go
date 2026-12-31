package licensing

import "time"

// SetClock lets a test choose the time.
func (l *License) SetClock(now func() time.Time) { l.now = now }
