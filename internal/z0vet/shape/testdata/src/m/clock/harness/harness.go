package harness

import (
	"testing"
	"time"
)

// a package that imports "testing" (a harness, a shared suite) is not read
func Wait(t *testing.T) time.Time { return time.Now() }
