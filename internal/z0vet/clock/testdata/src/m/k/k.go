package k

import (
	"context"
	"fmt"
	"time"

	"m"
	"m/internal/model"
)

const live = `SELECT id FROM tokens t WHERE t.expires_at > now() AND now() > t.used_at`

const marks = `SELECT 1 FROM users WHERE least(clock_timestamp(), seen_at) IS NOT NULL AND created_at = $1`

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func gt(string, any) {}

// the shape of 18.18 M1: the request's instant proposed for a column the trigger compares with clock_timestamp()
func addNext(req m.Request, rec map[string]any, age time.Duration) {
	rec["not_before"] = stamp(req.At.Add(age)) // want `writes an instant of Go's clock into not_before`
	rec["created_at"] = stamp(req.At)          // created_at is compared with $1, never the database's clock
	rec["label"] = fmt.Sprint(age)
}

func writes(ctx context.Context, rec map[string]any) {
	now := m.At(ctx)
	end := now.Add(time.Hour)
	rec["expires_at"] = end.Format(time.RFC3339)     // want `into expires_at`
	_ = map[string]any{"used_at": model.AtFrom(ctx)} // want `into used_at`
	gt("seen_at", time.Now().UTC())                  // want `into seen_at`
	rec["expires_at"] = time.Unix(0, 0)              // the epoch: no clock
	rec["used_at"] = now.Sub(time.Time{}).String()   // a duration made of an instant is no instant
	rec["expires_at"] = stamp(now)                   //z0vet:clock a use by design, with its reason
	//z0vet:clock the line above a write covers it
	rec["used_at"] = now
	rec["seen_at"] = now /* want `//z0vet:clock needs its reason` `into seen_at` */ //z0vet:clock
}
