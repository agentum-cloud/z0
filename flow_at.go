// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// The date trigger `at` (docs/flow.md, "Dates"): the delivery of the row of the activation of a version with `at` is a scan. As the account of its flow
// it lists the records of the trigger's resource that came due since the cursor of the flow (the field, plus the offset, is in (cursor, now]), and the
// ones written since the cursor whose date now lies in the past and after the activation (a date edited into the past), and makes one run for each
// whose criteria hold on what the account reads of it. The key of the run is at:<flow>:<record>:<due instant>: one run for a record and an instant,
// whoever scans and however often. The cursor is the flow's (flows.scanned_until), moved to the scan's now once every record of the window has its run.

// scan is the delivery of the row of the `at` version ver of the event.
func (r *flowRunner) scan(ev Event, ver map[string]any, a fl.At) error {
	vid, fid := ev.RecordID, flowStr(ver, "flow_id")
	res, found := r.e.ops.Resource(a.Resource)
	field, hasField := res.Field(a.Field)
	trig, err := fl.TriggerOf(ver["definition"])
	if !found || !hasField || err != nil {
		slog.Warn("flow: a date trigger ended, its definition names no resource or field", "version", vid)
		return nil
	}
	cursor, ok := r.cursor(fid, ev.At, true) // the first activation of a flow starts its scan: no date before it is due
	if !ok {
		return r.later()
	}
	from := cursor // the lower end of the dates that are due: the flow's cursor, but never before the activation of this version
	if ev.At.After(from) {
		from = ev.At
	}
	now := r.e.now()
	if now.After(from) {
		// A read of the flow's account, as a trigger's pre-read is: no run exists yet, so no run token, and the trigger key it will have.
		as := WithAuthority(context.WithoutCancel(r.ctx), As(Principal{Actor: fid, Kind: KindService, Claims: map[string]any{"trigger_key": fl.KeyAt + fid}}))
		bound := func(t time.Time) string {
			if field.Type == model.Date { // a date has no time: a bound cut to its day keeps every record that can lie inside, the exact test is made below
				return t.UTC().Format(time.DateOnly)
			}
			return model.TimeText(t)
		}
		hi := bound(now.Add(-a.Offset))
		windows := []struct {
			query url.Values
			ok    func(due time.Time) bool
		}{
			{url.Values{a.Field + "_gt": {bound(from.Add(-a.Offset))}, a.Field + "_lte": {hi}}, func(due time.Time) bool { return due.After(from) && !due.After(now) }},
			// updated_at is the database's clock and the cursor the engine's, and a write is stamped when it began: the records written since the cursor less the
			// write time budget are listed, so a commit that lagged or a clock that drifts by less than it loses nothing; a record listed twice has its key
			{url.Values{"updated_at_gt": {model.TimeText(cursor.Add(-postgres.RetryBudget))}, a.Field + "_lte": {hi}, a.Field + "_gte": {bound(ev.At.Add(-a.Offset))}}, func(due time.Time) bool { return !due.Before(ev.At) && !due.After(now) }},
		}
		done := map[string]bool{}
		for _, w := range windows {
			recs, code := r.listAll(as, "/"+res.Plural, w.query, 0)
			switch {
			case code == http.StatusOK:
			case code >= 400 && code < 500 && code != 408 && code != 429: // the flow may not read the resource: no run, as a trigger that may not read the record
				slog.Warn("flow: a date scan could not read the records", "flow", fid, "version", vid, "status", code)
				recs = nil
			default:
				return r.later()
			}
			for _, rec := range recs {
				due, has := a.Due(rec)
				key := fl.AtKey(fid, flowStr(rec, "id"), due)
				if !has || !w.ok(due) || done[key] {
					continue
				}
				done[key] = true
				st, err := r.startAt(ev, fid, key, trig, ver["definition"], a, rec, now)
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
		}
		if _, ok = r.cursor(fid, now, false); !ok {
			return r.later()
		}
	}
	return RetryAt(wall().Add(r.pollEvery()))
}

const (
	atDone  = iota // a run was made, or none is due: the next record
	atEnded        // the version is no longer in force: the row ends
	atLater        // the api could not answer: the delivery is made again
)

// startAt makes the run of one record that came due, when its criteria are TRUE on the record as the flow's account reads it.
func (r *flowRunner) startAt(ev Event, fid, key string, trig fl.Trigger, def any, a fl.At, rec map[string]any, now time.Time) (int, error) {
	in := r.e.ops.Input(a.Resource, rec)
	if ok, err := r.e.ops.Holds(trig, def, now, nil, in); err != nil || !ok { // undetermined: no run
		return atDone, err
	}
	// no started_by and no started_via: the run's chain is empty, as a schedule's, and the flow acts as itself
	body := map[string]any{"flow_id": fid, "flow_version_id": ev.RecordID, "record_id": flowStr(rec, "id"), "trigger_key": key, "input": in}
	code, m, _ := r.do(r.ctx, "POST", "/flow_runs", body)
	switch {
	case code == http.StatusCreated:
	case code == http.StatusConflict:
		if !strings.Contains(fmt.Sprint(m["errors"]), "trigger_key") {
			slog.Info("flow: a date made no run, a run of the flow is live for the record", "flow", fid, "version", ev.RecordID, "record", flowStr(rec, "id"))
		}
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "not_active"):
		slog.Info("flow: a date trigger ended, its version is no longer in force", "version", ev.RecordID)
		return atEnded, nil
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "due_moved"): // the date changed between the scan and the create: the new date has its own scan
	case code >= 400 && code < 500 && code != 408 && code != 429:
		slog.Warn("flow: a date's run was refused", "flow", fid, "version", ev.RecordID, "status", code)
	default:
		return atLater, nil
	}
	return atDone, nil
}

// cursor is the cursor of the flow fid, moved to `to` when `to` is after it (never back); with init only a cursor that is empty is set. ok is false when
// the flow could not be read or written, to be tried again.
func (r *flowRunner) cursor(fid string, to time.Time, init bool) (cur time.Time, ok bool) {
	for range 5 {
		flow, tag, ok := r.get("/flows/" + fid)
		if !ok {
			return time.Time{}, false
		}
		cur, _ = time.Parse(time.RFC3339Nano, flowStr(flow, fl.CursorKey))
		if !cur.IsZero() && (init || !to.After(cur)) {
			return cur, true
		}
		code, _, _ := r.do(r.ctx, "PATCH", "/flows/"+fid, map[string]any{fl.CursorKey: to.UTC().Format(time.RFC3339Nano)}, "If-Match", tag)
		switch {
		case code == http.StatusOK:
			return to, true
		case code != http.StatusPreconditionFailed: // another runner moved it first: read it again
			slog.Warn("flow: the cursor of a date scan could not be written", "flow", fid, "status", code)
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}

// listAll reads every page of a list as `as` (a short page is not the end: the cursor says when it is); with max above zero it stops at the page
// that brings the records to max or more, so the caller sees whether the list is longer than it takes.
func (r *flowRunner) listAll(as context.Context, path string, query url.Values, max int) (recs []map[string]any, code int) {
	q := url.Values{"limit": {"200"}}
	for k, v := range query {
		q[k] = v
	}
	for {
		code, page, _ := r.do(as, "GET", path+"?"+q.Encode(), nil)
		if code != http.StatusOK {
			return nil, code
		}
		items, _ := page["items"].([]any)
		for _, x := range items {
			if m, ok := x.(map[string]any); ok {
				recs = append(recs, m)
			}
		}
		next := flowStr(page, "next")
		if next == "" || max > 0 && len(recs) >= max {
			return recs, http.StatusOK
		}
		q.Set("cursor", next)
	}
}
