package h

import "time"

// Wait is code, not a test: a long sleep here is not this analyzer's business.
func Wait() { time.Sleep(2 * time.Second) }
