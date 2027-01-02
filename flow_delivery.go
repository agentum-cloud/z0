// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
)

// The outbox claim and reply stay outside the decision. Losing the
// commit reply leaves the tag retryable.
// Law: FlowDelivery.retry
func deliverTrigger(ctx context.Context, d driver.Delivery) error {
	a, ok := ctx.Value(appKey{}).(*App)
	if !ok {
		return errors.New("flow: no app for delivery")
	}
	auth := AsHandler(Handler{mark: a.marks[fl.HandlerName]})
	ctx, ok = auth.ctx(engine.ByItself(ctx))
	if !ok {
		return errors.New("flow: no handler authority")
	}
	ctx = model.WithRequestID(model.WithAt(ctx), model.NewID())
	var result string
	var page dateDecisions
	err := a.store.Do(ctx, func(tx model.Tx) error {
		result, page = "", dateDecisions{}
		if d.Reach.IsZero() {
			// A decided event stays final even after its version is gone.
			if done, e := tx.(model.TriggerTx).TriggerDecided(d.Event.ID + ":" + d.Version); e != nil || done {
				return e
			}
		}
		ver, err := a.triggerRead(ctx, tx, model.ResFlowVersion, d.Version)
		if err != nil {
			return err
		}
		d.Flow = driver.Str(ver, "flow_id")
		f, err := a.triggerRead(ctx, tx, model.ResFlow, d.Flow)
		if err != nil {
			return err
		}
		if d.Page != nil {
			page, err = a.decidePage(ctx, tx, d, ver, f)
		} else {
			result, err = a.decideTrigger(ctx, tx, d, ver, f)
		}
		return err
	})
	attrs := []any{"flow", d.Flow, "version", d.Version, "event", d.Event.ID, "record", d.Event.RecordID}
	if err != nil && !d.Reach.IsZero() && d.Page == nil && !driver.DeliveryWaits(err) {
		slog.Warn("flow: a date's run was refused", append(attrs, "err", err)...)
		return nil
	}
	if err != nil {
		return err
	}
	switch result {
	case "unread":
		slog.Warn("flow: a trigger made no run, the record could not be read", attrs...)
	case "live_run":
		if d.Reach.IsZero() {
			slog.Info("flow: a trigger made no run, a run of the flow is live for the record", attrs...)
		} else {
			slog.Info("flow: a date made no run, a run of the flow is live for the record", attrs...)
		}
	}
	if len(page.unread) > 0 {
		slog.Warn("flow: a date made no run, the records could not be read", "flow", d.Flow, "version", d.Version, "event", d.Event.ID, "records", page.unread)
	}
	// Each possible create needs its own rollback boundary. Recheck the date,
	// the account and the criteria in the transaction that creates the run.
	// A permanent failure ends just that date, so only a wait stops the page.
	for _, one := range page.matches {
		if err := deliverTrigger(ctx, one); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) triggerRead(ctx context.Context, tx model.Tx, resource, id string) (model.Record, error) {
	rec, ok, err := engine.TriggerRecord(ctx, tx, a.peers[resource], id, false)
	if err == nil && !ok {
		err = model.ErrNotFound
	}
	return rec, err
}

// Law: FlowDelivery.history
func (a *App) decideTrigger(ctx context.Context, tx model.Tx, d driver.Delivery, ver, f model.Record) (string, error) {
	ev, vid, fid := d.Event, d.Version, d.Flow
	outcomes := tx.(model.TriggerTx)
	date := !d.Reach.IsZero()
	key := ev.ID + ":" + vid
	var in model.Record
	record := ev.RecordID
	if date {
		at, _ := fl.AtOf(ver["definition"])
		raw, ok, err := engine.GetLive(tx, ev.Resource, record)
		if err != nil || !ok {
			return "", err
		}
		due, has := dueInWindow(d, at, f, raw)
		if !has {
			return "", nil
		}
		key = fl.AtKey(fid, record, due)
		digest := model.DateDigest(fid, record, due)
		// Law: FlowDelivery.replay
		if done, err := outcomes.TriggerDecided(digest); err != nil || done {
			return "", err
		}
		project, err := a.dateInput(ctx, tx, d, ver, at)
		if err != nil {
			return "", err
		}
		var reason string
		in, reason, err = project(raw, due)
		if err != nil {
			return "", err
		}
		if reason != "" {
			return reason, outcomes.DecideTrigger(digest, reason, vid, record, "")
		}
		return a.startTrigger(ctx, tx, d, f, in, key, digest)
	}
	res, found := a.peers[ev.Resource]
	if !found {
		return "", model.ErrNotFound
	}
	as, ok := triggerContext(ctx, fid, model.Chain(d.Via, ev.Actor), key)
	if !ok {
		return "", errors.New("flow: invalid trigger principal")
	}
	rec, shown, err := engine.TriggerRecord(as, tx, res, record, ev.Op == model.OpDelete)
	if err != nil {
		return "", err
	}
	// Law: FlowDelivery.unread_iff_denied
	if !shown {
		if _, exists, err := tx.Get(ev.Resource, record); err != nil {
			return "", err
		} else if !exists {
			record = ""
		}
		return "unread", outcomes.DecideTrigger(key, "unread", vid, record, "")
	}
	return a.startTrigger(ctx, tx, d, f, a.flow.Ops.Input(ev.Resource, rec), key, key)
}

func (a *App) startTrigger(ctx context.Context, tx model.Tx, d driver.Delivery, f, in model.Record, key, decision string) (string, error) {
	ev, vid, fid := d.Event, d.Version, d.Flow
	record := ev.RecordID
	outcomes := tx.(model.TriggerTx)
	decide := func(result, run string) (string, error) {
		return result, outcomes.DecideTrigger(decision, result, vid, record, run)
	}
	// Law: FlowDelivery.skip_iff_live
	limited, known := f[fl.FieldOneRunPerRecord].(bool)
	if !known {
		return "", model.ErrNotFound
	}
	if limited {
		blocker, err := outcomes.LiveRun(fid, record)
		if err != nil {
			return "", err
		}
		if blocker != "" {
			return decide("live_run", blocker)
		}
	}
	body := model.Record{"flow_id": fid, "flow_version_id": vid, "record_id": record, "trigger_key": key, "input": in}
	if d.Reach.IsZero() {
		body["started_by"] = ev.Actor
		if d.Via != "" {
			body["started_via"] = fl.ViaList(d.Via)
		}
	}
	run, err := engine.NewHandle(ctx, tx, a.peers, model.StampOf(ctx)).Create(model.ResFlowRun, body)
	if err != nil {
		return "", err
	}
	return decide("started", driver.Str(run, "id"))
}

// List the window once. No value from this read supplies the run's input.
// Law: FlowAt.due_attempted
func datePage(ctx context.Context, d driver.Delivery, at fl.At, after string) (ids []string, err error) {
	a := ctx.Value(appKey{}).(*App)
	err = a.store.View(ctx, func(tx model.Tx) error {
		var e error
		ids, e = tx.(model.TriggerTx).DatePage(at.Resource, at.Field, d.Flow, after, d.From, d.Reach, at.Offset)
		return e
	})
	return ids, err
}

func dueInWindow(d driver.Delivery, at fl.At, f, raw model.Record) (time.Time, bool) {
	act, err := time.Parse(time.RFC3339Nano, driver.Str(f, fl.FieldActivatedAt))
	due, has := at.Due(raw)
	return due, has && err == nil && at.Resource == d.Event.Resource && f["active_version_id"] == d.Version && due.After(act) && due.After(d.From) && !due.After(d.Reach) && (d.Due.IsZero() || due.Equal(d.Due))
}

func triggerContext(ctx context.Context, fid, via, key string) (context.Context, bool) {
	return As(Principal{Actor: fid, Via: via, Kind: KindService, Claims: map[string]any{"trigger_key": key}}).ctx(engine.ByItself(ctx))
}

// Use the same scopes and the same test on both paths to a date.
// Law: FlowDelivery.history
func (a *App) dateInput(ctx context.Context, tx model.Tx, d driver.Delivery, ver model.Record, at fl.At) (func(model.Record, time.Time) (model.Record, string, error), error) {
	trig, err := fl.TriggerOf(ver["definition"])
	if err != nil {
		return nil, err
	}
	as, ok := triggerContext(ctx, d.Flow, "", fl.TriggerPrefixAt+d.Flow)
	if !ok {
		return nil, errors.New("flow: invalid trigger principal")
	}
	project, err := engine.DateInput(as, tx, a.peers[at.Resource])
	if err != nil {
		return nil, err
	}
	return func(raw model.Record, due time.Time) (model.Record, string, error) {
		rec, err := project(raw)
		if err != nil {
			return nil, "", err
		}
		if _, shown := at.Due(rec); !shown {
			return nil, "unread", nil
		}
		in := a.flow.Ops.Input(at.Resource, rec)
		holds, err := a.flow.Ops.Holds(trig, ver["definition"], due, nil, in)
		if err != nil {
			return nil, "", err
		}
		if !holds {
			return nil, "not_matched", nil
		}
		return in, "", nil
	}, nil
}

type dateDecisions struct {
	matches []driver.Delivery
	unread  []string
}

// Decide every negative answer of this page in one snapshot and one insert.
func (a *App) decidePage(ctx context.Context, tx model.Tx, d driver.Delivery, ver, f model.Record) (dateDecisions, error) {
	var page dateDecisions
	at, ok := fl.AtOf(ver["definition"])
	if !ok || at.Resource != d.Event.Resource {
		return page, model.ErrNotFound
	}
	project, err := a.dateInput(ctx, tx, d, ver, at)
	if err != nil {
		return page, err
	}
	ids := make([]any, len(d.Page))
	for i, id := range d.Page {
		ids[i] = id
	}
	q := model.Query{Answer: true, Limit: model.MaxLimit, SortField: "id", SortType: model.Ref, Filters: []model.Where{{Field: "id", Cmp: model.In, Type: model.Ref, Value: ids}}}

	var skips []model.DateSkip
	for {
		rows, err := tx.List(at.Resource, q)
		if err != nil {
			return page, err
		}
		for _, raw := range rows {
			due, has := dueInWindow(d, at, f, raw)
			if !has {
				continue
			}
			id := driver.Str(raw, "id")
			_, reason, err := project(raw, due)
			if err != nil {
				return page, err
			}
			if reason != "" {
				skips = append(skips, model.DateSkip{Key: model.DateDigest(d.Flow, id, due), Reason: reason, Record: id})
				continue
			}
			one := d
			one.Event.RecordID, one.Page, one.Due = id, nil, due
			page.matches = append(page.matches, one)
		}
		if len(rows) == 0 || len(rows) == len(ids) {
			break
		}
		last := rows[len(rows)-1]
		q.After = &model.Position{Value: last["id"], ID: driver.Str(last, "id")}
	}
	if len(skips) > 0 {
		page.unread, err = tx.(model.TriggerTx).SkipDates(d.Version, skips)
	}
	return page, err
}
