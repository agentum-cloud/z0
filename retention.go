// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// retentionHandler is core's handler of the pass below: an authority only (no Func, no outbox). Where the Only of a plugin claims the delete or
// the erase of a resource (the audit trail), the pass acts as that plugin's handler; elsewhere as this one, and the rows of the table in force
// judge it as they judge any request: with no row that admits it, nothing is deleted or erased.
const retentionHandler = "z0_retention"

const (
	// retentionFloor is the longest a delivered outbox row stays (internal/outbox, 7 days) and one day more: no record is erased before the
	// message of its delete has gone out. ponytail: a constant of the outbox repeated here; a setting of the outbox keep would make it one source.
	retentionFloor = 8 * 24 * time.Hour
	// retentionBatch is the most records of one resource a pass reads at a time, oldest first, and retentionRounds the most rounds of one group of
	// resources in a pass. ponytail: a head of the list that never goes (a hold) hides the newer records behind it; page past it if that is seen.
	retentionBatch  = 1000
	retentionRounds = 100
)

// retain is one pass of retention (docs/audit.md, docs/schema.md "Erase"), run every purgeEvery: for each stored resource r a live record whose
// created_at is past keep_for@r is deleted, and a deleted record whose deleted_at is past erase_after@r (and the floor) is erased, with every
// record that names it, to a fixpoint, in one transaction (Handle.EraseDue). 0 is never, the default. A refusal is one line on stderr for each
// resource or group and pass; the next pass tries again. The pass reads the clock ONCE, from the database (dbNow): every window, and the
// expires_at a Private row is kept until, is judged against the instant the rows were stamped on (their deleted_at and expires_at are now()), so a
// host whose clock leads PostgreSQL's never erases a row before its end.
// Law: Reference.due_closure_erasable
func (a *App) retain(ctx context.Context, stderr io.Writer) {
	if a.snap == nil || len(a.peers) == 0 {
		return
	}
	rctx := a.carry(ctx)
	now, err := a.dbNow(rctx)
	if err != nil {
		if ctx.Err() == nil {
			_, _ = fmt.Fprintf(stderr, "z0: retention: the database's clock: %v\n", err)
		}
		return
	}
	names := make([]string, 0, len(a.peers))
	for n, r := range a.peers {
		if !r.Unstored {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	win := map[string]time.Duration{} // erase_after of each resource
	for _, n := range names {
		// each key is read on its own: a delete the rows refuse does not keep the erase of the same resource from its window
		k, err := keepFor.committedAt(rctx, keepFor.Key+"@"+n)
		if err == nil && k > 0 && !a.peers[n].Private { // a Private record is deleted by its parent's cascade alone (keep_for@ of it is refused)
			err = a.keep(rctx, n, now.Add(-k))
		}
		var werr error
		win[n], werr = eraseAfter.committedAt(rctx, eraseAfter.Key+"@"+n)
		if err = errors.Join(err, werr); err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(stderr, "z0: retention of %s: %v\n", n, err)
		}
	}
	for _, g := range a.retentionGroups(names) {
		if !slices.ContainsFunc(g, func(n string) bool { return win[n] > 0 }) {
			continue
		}
		if err := a.erase(rctx, g, win, now); err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(stderr, "z0: retention: erase in %v: %v\n", g, err)
		}
	}
}

// dbNow is the database's now(), read in a read transaction of its own: the one instant of a pass of retention.
// Law: Tokens.erase_one_clock
func (a *App) dbNow(ctx context.Context) (at time.Time, err error) {
	err = a.store.View(ctx, func(tx model.Tx) error {
		// the Postgres transaction's, as a Hook's NowFrom reads it
		c, ok := tx.(interface{ Now() (time.Time, error) })
		if !ok { //mutant:equivalent drop-cond the store is PostgreSQL only: its transaction always has Now
			return errors.New("the store's transaction has no clock of the database")
		}
		at, err = c.Now()
		return err
	})
	return at, err
}

// owner is the handler the pass acts as for op ("delete" or "erase") on resource: the plugin whose Only claims it, else z0_retention.
func (a *App) owner(resource, op string) string {
	if o := a.peers[resource].Only[op]; a.marks[o] != nil {
		return o
	}
	return retentionHandler
}

// keep deletes the live records of resource created before cutoff, oldest first, up to retentionBatch, each as its owner: the first refusal
// ends the resource for this pass and is the error.
func (a *App) keep(ctx context.Context, resource string, cutoff time.Time) error {
	var ids []string
	err := a.store.View(ctx, func(tx model.Tx) error {
		ids = ids[:0]
		recs, err := tx.List(resource, model.Query{
			Filters:   []model.Where{{Field: "created_at", Type: model.Time, Cmp: model.Lte, Value: model.TimeText(cutoff)}},
			SortField: "created_at", SortType: model.Time, Limit: retentionBatch,
		})
		for _, rec := range recs {
			ids = append(ids, fmt.Sprint(rec["id"]))
		}
		return err
	})
	if err != nil {
		return err
	}
	auth := AsHandler(Handler{mark: a.marks[a.owner(resource, "delete")]})
	for _, id := range ids {
		if err := Do(ctx, auth, func(tx Tx) error { _, err := tx.Delete(resource, id); return err }); err != nil && !errors.Is(err, ErrNotFound) {
			return fmt.Errorf("delete of %s %s: %w", resource, id, err)
		}
	}
	return nil
}

// retentionGroups are the connected components of the stored resources by their Ref edges, either way: the records of one group may name each
// other, so they are erased together; two groups never name each other.
func (a *App) retentionGroups(names []string) [][]string {
	root := map[string]string{}
	var find func(string) string
	find = func(n string) string {
		if root[n] != n {
			root[n] = find(root[n])
		}
		return root[n]
	}
	for _, n := range names {
		root[n] = n
	}
	for _, n := range names {
		for _, f := range a.peers[n].Fields {
			if _, ok := root[f.Target]; f.Type == model.Ref && ok {
				root[find(n)] = find(f.Target)
			}
		}
	}
	by := map[string][]string{}
	for _, n := range names { // names is sorted: the groups and their members are
		by[find(n)] = append(by[find(n)], n)
	}
	var out [][]string
	for _, n := range names {
		if g, ok := by[n]; ok {
			out = append(out, g)
		}
	}
	return out
}

// expires says the pass keeps the rows of resource until their expires_at: a Private resource with a required Time field expires_at (a token's
// end: a used refresh row is kept until it, so its replay revokes the family). A row of such a resource is erased only when both its erase_after
// and its expires_at have passed.
func (a *App) expires(resource string) bool {
	r := a.peers[resource]
	if !r.Private {
		return false
	}
	return slices.ContainsFunc(r.Fields, func(f model.Field) bool { return f.Name == "expires_at" && f.Type == model.Time && !f.Optional })
}

// instant is the time a stored record holds in a Time field: the zero time when it holds none.
func instant(v any) (at time.Time) {
	switch v := v.(type) {
	case time.Time:
		return v
	case string:
		at, _ = time.Parse(time.RFC3339, v)
	}
	return at
}

// erase erases the due deleted records of the group g, a round at a time: the seeds of a round are the oldest deleted records of each
// resource past their window, and the transaction erases them with all that names them. It stops at a round that erases nothing (every seed held:
// the rows refuse it, a run names it, or a record that names it is not yet due) or that the database refuses (ErrStillNamed: a record outside the
// set named a member), with one error that says so. Each round is a transaction of its own, bounded by erase_set_max: a reader between two rounds
// sees a part of the due rows erased, and a used refresh row that is not due is still found.
// Law: Chunks.erase_part_keeps_reuse
func (a *App) erase(ctx context.Context, g []string, win map[string]time.Duration, now time.Time) error {
	cutoff := func(res string) time.Duration { return max(win[res], retentionFloor) }
	due := func(res string, rec model.Record) bool {
		return win[res] > 0 && !instant(rec["deleted_at"]).IsZero() && !instant(rec["deleted_at"]).After(now.Add(-cutoff(res))) &&
			(!a.expires(res) || !instant(rec["expires_at"]).After(now))
	}
	auth := AsHandler(Handler{mark: a.marks[retentionHandler]})
	for range retentionRounds {
		var seeds []engine.Member
		err := a.store.View(ctx, func(tx model.Tx) error {
			seeds = seeds[:0]
			for _, res := range g {
				if win[res] <= 0 {
					continue
				}
				filters := []model.Where{{Field: "deleted_at", Type: model.Time, Cmp: model.Lte, Value: model.TimeText(now.Add(-cutoff(res)))}}
				if a.expires(res) { // a row whose expires_at is still ahead stays (a head of rows that stay would hide the newer ones)
					filters = append(filters, model.Where{Field: "expires_at", Type: model.Time, Cmp: model.Lte, Value: model.TimeText(now)})
				}
				recs, err := tx.List(res, model.Query{
					Filters:   filters,
					SortField: "deleted_at", SortType: model.Time, Limit: retentionBatch, IncludeDeleted: true,
				})
				if err != nil {
					return err
				}
				for _, rec := range recs {
					seeds = append(seeds, engine.Member{Resource: res, ID: fmt.Sprint(rec["id"]), Handler: a.owner(res, "erase")})
				}
			}
			return nil
		})
		if err != nil || len(seeds) == 0 {
			return err
		}
		var erased, left []engine.Member
		err = Do(ctx, auth, func(tx Tx) (err error) {
			erased, left, err = tx.d.EraseDue(seeds, func(res string) string { return a.owner(res, "erase") }, due, eraseSetMax.Get(ctx))
			return err
		})
		switch {
		case errors.Is(err, model.ErrStillNamed):
			return errors.New("a record outside the set still names one of the due records; it is tried again at the next pass")
		case err != nil:
			return err
		case len(erased) == 0:
			return fmt.Errorf("%d due records stay: a row of the table in force refuses their erase (the handler is %s unless a plugin's Only claims it), a flow run names one, a record that names one is not yet due, or the records that name one pass z0.data.erase_set_max (the Error lines name them)", len(left), retentionHandler)
		}
	}
	return nil
}
