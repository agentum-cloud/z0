package model

import (
	"context"
	"time"
)

// AtFrom is the instant of the request of ctx.
func AtFrom(context.Context) time.Time { return time.Time{} }
