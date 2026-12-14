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

// The date trigger `at` (docs/flow.md, "Dates") has two paths to a run, both for a due d with activated_at < d (the activation instant itself is not
// covered). The scan is the delivery of the row of the activation of a version with `at`: as the account of its flow it moves the flow's reach
// (flows.scan_reach) to its now, then lists the records of the trigger's resource whose field plus offset lies in (cursor, now], page after page at
// SERIALIZABLE READ ONLY, and makes one run for each whose criteria hold on what the account reads of it; the cursor (flows.scanned_until) moves to
// its now once every record of the window has its run. The row is the delivery of the outbox row a write of a watched record left (tag due:<vid>,
// written in the write's own transaction): it makes the run when d is at most the reach, that is when a scan already began to read past d. The key
// of the run is at:<flow>:<record>:<due instant>: one run for a record and an instant, whichever path and however often.

// asFlow is the flow's account as a date's read is made, as a trigger's pre-read is: no run exists yet, so no run token, and the trigger key it will have.
func (r *flowRunner) asFlow(fid string) context.Context {
	return WithAuthority(context.WithoutCancel(r.ctx), As(Principal{Actor: fid, Kind: KindService, Claims: map[string]any{"trigger_key": fl.KeyAt + fid}}))
}

// readRefused is a status of a read that no waiting mends: the flow may not read, or the record is gone. A 409 is the contention of a page
// (40001 of its SERIALIZABLE READ ONLY transaction): the read is made again.
func readRefused(code int) bool {
	return code >= 400 && code < 500 && code != 408 && code != 409 && code != 429
}

// scan is the delivery of the row of the `at` version ver of the event.
// Law: FlowAt.cursor_covered
func (r *flowRunner) scan(ev Event, ver map[string]any, a fl.At) error {
	vid, fid := ev.RecordID, flowStr(ver, "flow_id")
	res, found := r.e.ops.Resource(a.Resource)
	field, hasField := res.Field(a.Field)
	trig, err := fl.TriggerOf(ver["definition"])
	if !found || !hasField || err != nil {
		slog.Warn("flow: a date trigger ended, its definition names no resource or field", "version", vid)
		return nil
	}
	cursor, ok := r.cursor(fid, fl.CursorKey, ev.At, true) // the first activation of a flow starts its scan: no date at or before it is due
	if !ok {
		return r.later()
	}
	from := cursor // the lower end of the dates that are due: the flow's cursor, but never before the activation of this version
	if ev.At.After(from) {
		from = ev.At
	}
	now := r.e.now()
	if now.After(from) {
		// The reach first, committed before the first page: a write that commits after this pass lists has its row, and the row sees a reach at
		// or past its due (a reach is never moved back). Law: FlowAt.due_attempted
		if _, ok = r.cursor(fid, fl.ReachKey, now, false); !ok {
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
		recs, code := r.listAll(postgres.WithSerialRead(r.asFlow(fid)), "/"+res.Plural, query, 0)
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
			st, err := r.startAt(vid, fid, fl.AtKey(fid, flowStr(rec, "id"), due), trig, ver["definition"], a, rec, now)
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
		if _, ok = r.cursor(fid, fl.CursorKey, now, false); !ok {
			return r.later()
		}
	}
	return RetryAt(wall().Add(r.pollEvery()))
}

// due is the delivery of the row a write of a record of the `at` version vid left (tag due:<vid>): the run of the record's due d, read now as the flow's
// account, when activated_at < d <= scan_reach. A d past the reach is left to the pass that reaches it, which lists after this read and so after the
// write's commit; no clock is read. A version no longer in force, a record gone or one the flow may not read makes no run.
// Law: FlowAt.due_attempted
func (r *flowRunner) due(ev Event, vid string) error {
	code, ver, _ := r.do(r.ctx, "GET", "/flow_versions/"+vid, nil)
	if code != http.StatusOK {
		return r.ended(code)
	}
	fid := flowStr(ver, "flow_id")
	code, flow, _ := r.do(r.ctx, "GET", "/flows/"+fid, nil)
	if code != http.StatusOK {
		return r.ended(code)
	}
	a, isAt := fl.AtOf(ver["definition"])
	res, found := r.e.ops.Resource(a.Resource)
	trig, err := fl.TriggerOf(ver["definition"])
	act, actErr := time.Parse(time.RFC3339Nano, flowStr(flow, fl.ActivatedKey))
	reach, reachErr := time.Parse(time.RFC3339Nano, flowStr(flow, fl.ReachKey))
	if !isAt || !found || err != nil || a.Resource != ev.Resource || flowStr(flow, "active_version_id") != vid || actErr != nil || reachErr != nil {
		return nil // not the version in force, or no pass began yet: the first pass lists the record
	}
	code, rec, _ := r.do(r.asFlow(fid), "GET", "/"+res.Plural+"/"+url.PathEscape(ev.RecordID), nil)
	if code != http.StatusOK {
		return r.ended(code)
	}
	d, has := a.Due(rec)
	// Law: FlowAt.no_run_before_activation
	if !has || !d.After(act) || d.After(reach) {
		return nil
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
func (r *flowRunner) ended(code int) error {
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

// startAt makes the run of the record rec of version vid that came due, when its criteria are TRUE at the instant now on the record as the flow's
// account reads it.
func (r *flowRunner) startAt(vid, fid, key string, trig fl.Trigger, def any, a fl.At, rec map[string]any, now time.Time) (int, error) {
	in := r.e.ops.Input(a.Resource, rec)
	if ok, err := r.e.ops.Holds(trig, def, now, nil, in); err != nil || !ok { // undetermined: no run
		return atDone, err
	}
	// no started_by and no started_via: the run's chain is empty, as a schedule's, and the flow acts as itself
	body := map[string]any{"flow_id": fid, "flow_version_id": vid, "record_id": flowStr(rec, "id"), "trigger_key": key, "input": in}
	code, m, _ := r.do(r.ctx, "POST", "/flow_runs", body)
	switch {
	case code == http.StatusCreated:
	case code == http.StatusConflict && m["code"] == "contention": // the create could not be serialized in its budget: made again
		return atLater, nil
	case code == http.StatusConflict:
		if !strings.Contains(fmt.Sprint(m["errors"]), "trigger_key") {
			slog.Info("flow: a date made no run, a run of the flow is live for the record", "flow", fid, "version", vid, "record", flowStr(rec, "id"))
		}
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "not_active"):
		slog.Info("flow: a date trigger ended, its version is no longer in force", "version", vid)
		return atEnded, nil
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "due_moved"): // the date changed between the read and the create: the new date has its own row
	case code >= 400 && code < 500 && code != 408 && code != 429:
		slog.Warn("flow: a date's run was refused", "flow", fid, "version", vid, "status", code)
	default:
		return atLater, nil
	}
	return atDone, nil
}

// cursor is the instant the field key (the cursor or the reach) of the flow fid holds, moved to `to` when `to` is after it (never back); with init only
// an empty one is set. ok is false when the flow could not be read or written, to be tried again.
func (r *flowRunner) cursor(fid, key string, to time.Time, init bool) (cur time.Time, ok bool) {
	for range 5 {
		flow, tag, ok := r.get("/flows/" + fid)
		if !ok {
			return time.Time{}, false
		}
		cur, _ = time.Parse(time.RFC3339Nano, flowStr(flow, key))
		if !cur.IsZero() && (init || !to.After(cur)) {
			return cur, true
		}
		code, _, _ := r.do(r.ctx, "PATCH", "/flows/"+fid, map[string]any{key: to.UTC().Format(time.RFC3339Nano)}, "If-Match", tag)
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
