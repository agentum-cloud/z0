// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The date trigger `at` (docs/flow.md, "Dates") has two paths to a run, both for a due d with activated_at < d (the activation instant itself is not
// covered), both judging the criteria at d. The scan is the delivery of the row of the activation of a version with `at`: as the account of its flow it moves
// the reach of the version (its flow_scans row, scan_reach) to its now, then lists the records of the trigger's resource whose field plus offset lies in
// (cursor, now], page after page at SERIALIZABLE READ ONLY, and makes one run for each whose criteria hold at its due on what the account reads of it; the
// cursor (scanned_until of the same row) moves to its now once every record of the window has its run. The scan state is a row of its own for each version:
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
	field, hasField := res.Field(a.Field)
	trig, err := fl.TriggerOf(ver["definition"])
	if !found || !hasField || err != nil {
		slog.Warn("flow: a date trigger ended, its definition names no resource or field", "version", vid)
		return nil
	}
	cursor, ok := r.cursor(vid, fl.FieldScannedUntil, ev.At, true) // the first scan of a version starts at its activation: no date at or before it is due
	if !ok {
		return r.later()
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
			return r.later()
		}
		bound := func(t time.Time) string {
			if field.Type == model.Date { // a date has no time: a bound cut to its day keeps every record that can lie inside, the exact test is made below
				return t.UTC().Format(time.DateOnly)
			}
			return model.TimeText(t)
		}
		// Every page at SERIALIZABLE READ ONLY: a write that began before the activation (its Match saw no flow) and commits after a page that missed
		// it is aborted by PostgreSQL, and its rerun sees the activation and has its row; a page that is aborted answers 409 and the pass runs later.
		query := url.Values{a.Field + "_gt": {bound(from.Add(-a.Offset))}, a.Field + "_lte": {bound(now.Add(-a.Offset))}}
		recs, code := r.listAll(r.Engine.Host.SerialRead(r.asFlow(fid)), "/"+res.Plural, query, 0)
		switch {
		case code == http.StatusOK:
		case readRefused(code): // the flow may not read the resource: no run, as a trigger that may not read the record
			slog.Warn("flow: a date scan could not read the records", "flow", fid, "version", vid, "status", code)
			recs = nil
		default:
			return r.later()
		}
		for _, rec := range recs {
			due, has := a.Due(rec)
			if !has || !due.After(from) || due.After(now) {
				continue
			}
			st, err := r.startAt(vid, fid, fl.AtKey(fid, Str(rec, "id"), due), trig, ver["definition"], a, rec, due)
			if err != nil {
				return err // criteria that cannot be judged: the row backs off and ends dead, in the operator's list
			}
			switch st {
			case atEnded:
				return nil
			case atLater:
				return r.later()
			}
		}
		if _, ok = r.cursor(vid, fl.FieldScannedUntil, now, false); !ok {
			return r.later()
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
	trig, err := fl.TriggerOf(ver["definition"])
	act, actErr := time.Parse(time.RFC3339Nano, Str(flow, fl.FieldActivatedAt))
	reach, reachErr := time.Parse(time.RFC3339Nano, Str(scan, fl.FieldScanReach)) // no row, or no reach: no pass began yet
	if !isAt || !found || err != nil || a.Resource != ev.Resource || Str(flow, "active_version_id") != vid || actErr != nil || reachErr != nil {
		return nil // not the version in force, or no pass began yet: the first pass lists the record
	}
	code, rec, _ := r.Do(r.asFlow(fid), "GET", "/"+res.Plural+"/"+url.PathEscape(ev.RecordID), nil)
	if code != http.StatusOK {
		return r.ended(code)
	}
	d, has := a.Due(rec)
	// Law: FlowAt.no_run_before_activation
	if !has || !d.After(act) {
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
		if err := r.scan(model.Event{RecordID: vid, At: act}, ver, a); err != nil && !errors.As(err, &wait) { // a pass now; its RetryAt is the scan row's
			return err
		}
		return r.later() // the pass reached d (and made the run) or failed: the row looks again, and finds the run made or makes it, once
	}
	switch st, err := r.startAt(vid, fid, fl.AtKey(fid, ev.RecordID, d), trig, ver["definition"], a, rec, d); {
	case err != nil:
		return err
	case st == atLater:
		return r.later()
	}
	return nil
}

// ended is the end of a delivery whose read answered code: done for a refusal no waiting mends (gone, or not readable), else made again later.
func (r *Runner) ended(code int) error {
	if readRefused(code) {
		return nil
	}
	return r.later()
}

const (
	atDone  = iota // a run was made, or none is due: the next record
	atEnded        // the version is no longer in force: the row ends
	atLater        // the api could not answer: the delivery is made again
)

// startAt makes the run of the record rec of version vid that came due, when its criteria are TRUE at the instant `at` (the due, on both paths) on the
// record as the flow's account reads it.
func (r *Runner) startAt(vid, fid, key string, trig fl.Trigger, def any, a fl.At, rec map[string]any, at time.Time) (int, error) {
	in := r.Engine.Ops.Input(a.Resource, rec)
	if ok, err := r.Engine.Ops.Holds(trig, def, at, nil, in); err != nil || !ok { // undetermined: no run
		return atDone, err
	}
	// no started_by and no started_via: the run's chain is empty, as a schedule's, and the flow acts as itself
	body := map[string]any{"flow_id": fid, "flow_version_id": vid, "record_id": Str(rec, "id"), "trigger_key": key, "input": in}
	code, m, _ := r.Do(r.Ctx, "POST", "/flow_runs", body)
	switch {
	case code == http.StatusCreated:
	case contended(code, m): // the create could not be serialized in its budget: made again
		return atLater, nil
	case code == http.StatusConflict:
		if !strings.Contains(fmt.Sprint(m["errors"]), "trigger_key") {
			slog.Info("flow: a date made no run, a run of the flow is live for the record", "flow", fid, "version", vid, "record", Str(rec, "id"))
		}
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.FaultNotActive):
		slog.Info("flow: a date trigger ended, its version is no longer in force", "version", vid)
		return atEnded, nil
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.FaultDueMoved): // the date changed between the read and the create: the new date has its own row
	case code >= 400 && code < 500 && code != 408 && code != 429:
		slog.Warn("flow: a date's run was refused", "flow", fid, "version", vid, "status", code)
	default:
		return atLater, nil
	}
	return atDone, nil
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
				slog.Warn("flow: the scan state of a date trigger could not be made", "version", vid, "status", code)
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
			slog.Warn("flow: the scan state of a date trigger could not be written", "version", vid, "status", code)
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
