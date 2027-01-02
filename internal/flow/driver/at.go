// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/jackc/pgx/v5/pgconn"
)

// The date trigger `at` (docs/flow.md, "Dates") has two paths to a run, both for a due d with activated_at < d (the activation instant itself is not
// covered), both judging the criteria at d. The scan is the delivery of the row of the activation of a version with `at`: as the account of its flow it moves
// the reach of the version (its flow_scans row, scan_reach) to its now, then lists the records of the trigger's resource whose field plus offset lies in
// (cursor, now], page after page at SERIALIZABLE READ ONLY, and makes one run for each whose criteria hold at its due on what the account reads of it; the
// cursor (scanned_until of the same row) moves to its now after the window is decided. The scan state is a row of its own for each version:
// no Match reads it, so a pass aborts no write that is open across it, and the pass of a version that was retired moves nothing of its successor. The
// row is the delivery of the outbox row a write of a watched record left (tag due:<vid>, written in the write's own transaction): it makes the run when d
// is at most the reach, that is when a scan already began to read past d. The key of the run is at:<flow>:<record>:<due instant>: one run for a record
// and an instant, whichever path and however often.

// asFlow is the flow's account as a date's read is made, as a trigger's pre-read is: no run exists yet, so no run token, and the trigger key it will have.
func (r *Runner) asFlow(fid string) context.Context {
	return r.Engine.Host.AsFlow(context.WithoutCancel(r.Ctx), fid, "", fl.TriggerPrefixAt+fid)
}

// readRefused is a status of a read that no waiting mends: the flow may not read, or the record is gone. A 409 is the contention of a page
// (40001 of its SERIALIZABLE READ ONLY transaction): the read is made again.
func readRefused(code int) bool {
	return code >= 400 && code < 500 && code != 408 && code != 409 && code != 429
}

// scan is the delivery of the row of the `at` version ver of the event.
// Law: FlowAt.cursor_covered
func (r *Runner) scan(ev model.Event, ver map[string]any, a fl.At) error {
	vid, fid := ev.RecordID, Str(ver, "flow_id")
	res, found := r.Engine.Ops.Resource(a.Resource)
	_, hasField := res.Field(a.Field)
	_, err := fl.TriggerOf(ver["definition"])
	if !found || !hasField || err != nil {
		slog.Warn("flow: a date trigger ended, its definition names no resource or field", "version", vid)
		return nil
	}
	cursor, ok := r.cursor(vid, fl.FieldScannedUntil, ev.At, true) // the first scan of a version starts at its activation: no date at or before it is due
	if !ok {
		return r.scanWait(fid, vid, errScanState)
	}
	from := cursor // the lower end of the dates that are due: the version's cursor, but never before its latest activation
	if ev.At.After(from) {
		from = ev.At
	}
	now := r.Engine.now()
	if now.After(from) {
		// The reach first, committed before the first page: a write that commits after this pass lists has its row, and the row sees a reach at
		// or past its due (a reach is never moved back). Law: FlowAt.due_attempted
		if _, ok = r.cursor(vid, fl.FieldScanReach, now, false); !ok {
			return r.scanWait(fid, vid, errScanState)
		}
		// The page lists only undecided keys. A retry after a lost lease
		// starts at the first key still due, including ties at midnight.
		d := Delivery{Event: ev, Version: vid, Flow: fid, From: from, Reach: now}
		d.Event.Resource = a.Resource
		after := ""
		for {
			ids, err := r.Engine.Host.DatePage(r.Engine.Host.SerialRead(r.Ctx), d, a, after)
			if err != nil {
				return r.scanWait(fid, vid, err)
			}
			if len(ids) == 0 {
				break
			}
			d.Page = ids
			if err := r.Engine.Host.Deliver(r.Ctx, d); err != nil { // of the page and never of one record (Deliver), so every later date would go with it
				return r.scanWait(fid, vid, err)
			}
			if len(ids) < model.MaxLimit {
				break
			}
			after = ids[len(ids)-1]
		}
		if _, ok = r.cursor(vid, fl.FieldScannedUntil, now, false); !ok {
			return r.scanWait(fid, vid, errScanState)
		}
	}
	return &outbox.WaitError{At: wall().Add(r.nextPass(fid, res, a, now))}
}

// nextPass is how long after now the next pass of the scan comes: at the next due the flow's account reads, never later than P. The read is
// one page of the records due in (now, now + P], made as the flow at READ COMMITTED (no SERIALIZABLE page: it only says when to look; a due a
// cursor ahead of now covered already costs one pass that finds nothing). On a Sort() field it is the one earliest row (sort, limit 1); on any
// other, the earliest of the first page, so a window of more than a page can come up to P late, at the clamp (docs/flow.md, "Dates"): one page,
// whatever a writer of the resource puts in the window. A record that commits after the read with an earlier due is a phantom it misses: its run
// comes at the clamp, now + P, from the next pass, or from its own write's row (due), once by the key of its instant.
// Law: FlowAt.cursor_covered
func (r *Runner) nextPass(fid string, res model.Resource, a fl.At, now time.Time) time.Duration {
	p := r.pollEvery()
	field, _ := res.Field(a.Field)
	bound := func(t time.Time) string {
		if field.Type == model.Date { // a date's due is its midnight plus the offset, so the day of the bound is exact
			return t.UTC().Format(time.DateOnly)
		}
		return model.TimeText(t)
	}
	q := url.Values{"limit": {"200"}, a.Field + "_gt": {bound(now.Add(-a.Offset))}, a.Field + "_lte": {bound(now.Add(p - a.Offset))}}
	if field.Sort {
		q["sort"], q["limit"] = []string{a.Field}, []string{"1"}
	}
	code, page, _ := r.Do(r.asFlow(fid), "GET", "/"+res.Plural+"?"+q.Encode(), nil)
	if code != http.StatusOK { // the read is refused or failed: P
		return p
	}
	items, _ := page["items"].([]any)
	for _, x := range items {
		rec, _ := x.(map[string]any)
		if due, has := a.Due(rec); has && due.Sub(now) < p {
			p = due.Sub(now)
		}
	}
	return p
}

// due is the delivery of the row a write of a record of the `at` version vid left (tag due:<vid>): the run of the record's due d, read now as the flow's
// account, when activated_at < d <= the reach of the version's scan row. A d past the reach is left to the pass that reaches it, which lists after this read
// and so after the write's commit: a d within P is that pass's, run by this row at d (the scan's row read its next due before this write), and a
// later d is read by a pass before it as its next due. A version no longer in force, a record gone or one the flow may not read makes no run.
// Law: FlowAt.due_attempted
func (r *Runner) due(ev model.Event, vid string) error {
	code, ver, _ := r.Do(r.Ctx, "GET", "/flow_versions/"+vid, nil)
	if code != http.StatusOK {
		return r.ended(code)
	}
	fid := Str(ver, "flow_id")
	code, flow, _ := r.Do(r.Ctx, "GET", "/flows/"+fid, nil)
	if code != http.StatusOK {
		return r.ended(code)
	}
	scan, _, _, ok := r.ScanRow(vid)
	if !ok {
		return r.later()
	}
	a, isAt := fl.AtOf(ver["definition"])
	res, found := r.Engine.Ops.Resource(a.Resource)
	_, err := fl.TriggerOf(ver["definition"])
	act, actErr := time.Parse(time.RFC3339Nano, Str(flow, fl.FieldActivatedAt))
	reach, reachErr := time.Parse(time.RFC3339Nano, Str(scan, fl.FieldScanReach)) // no row, or no reach: no pass began yet
	if !isAt || !found || err != nil || a.Resource != ev.Resource || Str(flow, "active_version_id") != vid || actErr != nil || reachErr != nil {
		return nil // not the version in force, or no pass began yet: the first pass lists the record
	}
	code, rec, _ := r.Do(r.asFlow(fid), "GET", "/"+res.Plural+"/"+url.PathEscape(ev.RecordID), nil)
	if code != http.StatusOK && !readRefused(code) {
		return r.later()
	}
	d, has := a.Due(rec)
	if code != http.StatusOK || !has {
		return r.deliver(Delivery{Event: ev, Version: vid, Reach: reach})
	}
	// Law: FlowAt.no_run_before_activation
	if !d.After(act) {
		return nil
	}
	if d.After(reach) { // no pass reached d yet: one comes at d, which the scan's own row may not know of (it read its next due before this write)
		now := r.Engine.now()
		switch {
		case d.After(now.Add(r.pollEvery())): // a pass before d reads it as its next due
			return nil
		case d.After(now):
			return &outbox.WaitError{At: wall().Add(d.Sub(now))}
		}
		var wait *outbox.WaitError
		if err := r.scan(model.Event{ID: ev.ID, RecordID: vid, At: act}, ver, a); err != nil && !errors.As(err, &wait) { // a pass now; its RetryAt is the scan row's
			return err
		}
		return r.later() // the pass reached d (and made the run) or failed: the row looks again, and finds the run made or makes it, once
	}
	return r.deliver(Delivery{Event: ev, Version: vid, Due: d, Reach: reach})
}

// Delivery identifies an event tag or a date within the scan's reach.
type Delivery struct {
	Event              model.Event
	Version, Via, Flow string
	Due, Reach, From   time.Time
	Page               []string
}

// A delivery may have committed even when its answer was lost. The
// decision key makes waiting safe, including on the long-lived scan row.
// Law: FlowDelivery.retry
func (r *Runner) deliver(d Delivery) error {
	if err := r.Engine.Host.Deliver(r.Ctx, d); !DeliveryWaits(err) {
		return err
	}
	return r.later()
}

// scanWait ends a pass that could not go on. A scan spends no attempt: a dead one would end every later date of its version.
func (r *Runner) scanWait(fid, vid string, err error) error {
	slog.Warn("flow: a date scan will try again", "flow", fid, "version", vid, "err", err)
	return r.later()
}

var errScanState = errors.New("its scan state could not be read or written")

// DeliveryWaits reports a temporary failure of a trigger decision. The
// store has already retried a unique or exclusion conflict once.
func DeliveryWaits(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, model.ErrContention) || errors.Is(err, model.ErrTimeout) || errors.Is(err, model.ErrOutcomeUnknown) {
		return true
	}
	if a, ok := errors.AsType[*model.Answer](err); ok {
		return a.Status == http.StatusConflict || a.Status == http.StatusTooManyRequests || a.Status == http.StatusRequestTimeout || a.Status == http.StatusServiceUnavailable || a.Code == "timeout"
	}
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pe.Code {
		case "23505", "23P01", "25006", "55P03": // 25006: the server has become a standby
			return true
		}
		for _, class := range []string{"08", "53", "57", "58"} { // the connection, no disk or memory, an operator, the system: never of the record
			if strings.HasPrefix(pe.Code, class) {
				return true
			}
		}
		return pe.Severity == "FATAL" || pe.SeverityUnlocalized == "FATAL"
	}
	_, network := errors.AsType[*net.OpError](err)
	return network || pgconn.SafeToRetry(err) || pgconn.Timeout(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// ended is the end of a delivery whose read answered code: done for a refusal no waiting mends (gone, or not readable), else made again later.
func (r *Runner) ended(code int) error {
	if readRefused(code) {
		return nil
	}
	return r.later()
}

// ScanRow is the scan row of the version vid (flow_scans, one for each version) and its tag: found is false when the version has none yet, ok when the
// reads could be made.
func (r *Runner) ScanRow(vid string) (row map[string]any, tag string, found, ok bool) {
	code, page, _ := r.Do(r.Ctx, "GET", "/flow_scans?limit=1&flow_version_id="+url.QueryEscape(vid), nil)
	if code != http.StatusOK {
		return nil, "", false, false
	}
	items, _ := page["items"].([]any)
	if len(items) == 0 {
		return nil, "", false, true
	}
	first, _ := items[0].(map[string]any)
	row, tag, ok = r.Get("/flow_scans/" + Str(first, "id")) // the row and its tag in one read, so a write with the tag never goes back
	return row, tag, ok, ok
}

// cursor is the instant the field key (the cursor or the reach) of the scan row of version vid holds, moved to `to` when `to` is after it (never back);
// with init only an empty one is set. The first use makes the row. ok is false when the row could not be read or written, to be tried again.
func (r *Runner) cursor(vid, key string, to time.Time, init bool) (cur time.Time, ok bool) {
	at := to.UTC().Format(time.RFC3339Nano)
	for range 5 {
		row, tag, found, ok := r.ScanRow(vid)
		if !ok {
			return time.Time{}, false
		}
		if !found {
			switch code, _, _ := r.Do(r.Ctx, "POST", "/flow_scans", map[string]any{"flow_version_id": vid, key: at}); {
			case code == http.StatusCreated:
				return to, true
			case code != http.StatusConflict: // the row of the version exists (another runner made it first) or the create was not serialized: read again
				slog.Debug("flow: the scan state of a date trigger could not be made", "version", vid, "status", code)
				return time.Time{}, false
			}
			continue
		}
		cur, _ = time.Parse(time.RFC3339Nano, Str(row, key))
		if !cur.IsZero() && (init || !to.After(cur)) {
			return cur, true
		}
		code, _, _ := r.Do(r.Ctx, "PATCH", "/flow_scans/"+Str(row, "id"), map[string]any{key: at}, "If-Match", tag)
		switch {
		case code == http.StatusOK:
			return to, true
		case code != http.StatusPreconditionFailed: // another runner moved it first: read it again
			slog.Debug("flow: the scan state of a date trigger could not be written", "version", vid, "status", code)
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}

// listAll reads every page of a list as `as` (a short page is not the end: the cursor says when it is); with max above zero it stops at the page
// that brings the records to max or more, so the caller sees whether the list is longer than it takes.
func (r *Runner) listAll(as context.Context, path string, query url.Values, max int) (recs []map[string]any, code int) {
	q := url.Values{"limit": {"200"}}
	for k, v := range query {
		q[k] = v
	}
	for {
		code, page, _ := r.Do(as, "GET", path+"?"+q.Encode(), nil)
		if code != http.StatusOK {
			return nil, code
		}
		items, _ := page["items"].([]any)
		for _, x := range items {
			if m, ok := x.(map[string]any); ok {
				recs = append(recs, m)
			}
		}
		next := Str(page, "next")
		if next == "" || max > 0 && len(recs) >= max {
			return recs, http.StatusOK
		}
		q.Set("cursor", next)
	}
}
