package m

import (
	"context"
	"time"
)

// Request is the request of a write: At is its instant, from Go's clock.
type Request struct{ At time.Time }

// At is the instant of the request of ctx.
func At(context.Context) time.Time { return time.Time{} }
