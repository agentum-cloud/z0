package clock // want `the clock exception "clock/clock.go: gone" matches nothing`

import (
	"time"
	t2 "time"
)

var pkgVar = time.Now // want `reads the clock \(time.Now\)`

func call() time.Time { return time.Now() } // want `reads the clock \(time.Now\)`

func alias() time.Time { return t2.Now() } // want `reads the clock \(time.Now\)`

func value() { f := time.Now; _ = f } // want `reads the clock \(time.Now\)`

// allowed is in the table
func allowed() time.Time { return time.Now() }

func measure(t time.Time) time.Duration { return time.Since(t) } // a duration, not a read of the clock

type clock struct{}

func (clock) Now() time.Time { return time.Time{} } // a method called Now is not time.Now
