// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
)

// Member is one record of a set erase and the handler whose mark judges its erase. Hold says it stays: a referrer that is not yet due.
type Member struct {
	Resource, ID string
	Handler      string
	Hold         bool
}

type member struct {
	Member
	rec model.Record // the stored record, raw
}

type memberKey struct{ resource, id string }

// referrerPage is how many referrers of one record a read takes at a time.
const referrerPage = 200

// EraseDue erases the deleted records seeds name together with every stored record, live or deleted, that names one of them, to a fixpoint (the
// set is closed under its referrers), in the Do's one transaction. Each member is judged as the erase of one record is, by the rows, as the
// handler it names (the rows refuse it, or a flow run still going names it: it stays); a member that stays, and every member it names, to a
// fixpoint, is dropped from the set. For the rest the files are released, ONE statement deletes the rows (Tx.EraseSet: the audit trigger masks the
// trail of each in its AFTER DELETE) and each event is enqueued. due says a referrer added by the closure is past its own window: one that is
// not stays, and so does what it names. The seeds that are live or gone are skipped. It answers the members erased and the ones left.
//
// A refusal of the rows, or of the database's foreign key (23503, a record outside the set named a member: ErrStillNamed), leaves the
// transaction to the caller; the caller skips the group for this round.
// Law: Reference.due_closure_erasable
func (h *Handle) EraseDue(seeds []Member, owner func(resource string) string, due func(resource string, rec model.Record) bool) (erased, left []Member, err error) {
	set := map[memberKey]*member{}
	var order []*member
	add := func(m Member, rec model.Record) {
		k := memberKey{m.Resource, m.ID}
		if _, dup := set[k]; !dup {
			e := &member{m, rec}
			set[k], order = e, append(order, e)
		}
	}
	for _, s := range seeds {
		rec, ok, err := h.tx.Get(s.Resource, s.ID)
		if err != nil {
			return nil, nil, err
		}
		if ok && !model.IsLive(rec) {
			add(s, rec)
		}
	}
	for i := 0; i < len(order); i++ { // the closure: every stored record that names a member
		m := order[i]
		if m.Hold {
			continue // it stays, so no one needs to be erased before it
		}
		r := h.peers[m.Resource]
		for _, in := range r.Inbound {
			q := model.Query{
				Filters:   []model.Where{{Field: in.Field, Type: model.Ref, Cmp: model.Eq, Value: m.ID}},
				SortField: "created_at", SortType: model.Time, Limit: referrerPage, IncludeDeleted: true,
			}
			for {
				recs, err := h.tx.List(in.From, q)
				if err != nil {
					return nil, nil, err
				}
				for _, rec := range recs {
					id, _ := rec["id"].(string)
					add(Member{Resource: in.From, ID: id, Handler: owner(in.From), Hold: model.IsLive(rec) || !due(in.From, rec)}, rec)
				}
				if len(recs) < referrerPage {
					break
				}
				last := recs[len(recs)-1]
				q.After = &model.Position{Value: last["created_at"], ID: fmt.Sprint(last["id"])}
			}
		}
	}
	for _, m := range order { // the rows judge each member, as the erase of one record does; no side effect yet
		if m.Hold {
			continue
		}
		r := h.peers[m.Resource]
		ctx := begin(model.WithActor(h.ctx, model.Actor{Handler: m.Handler}), h.by)
		_, ok, err := finish(ctx, h.tx, r, model.OpErase, m.ID, 0, nil, func(_, _ model.Record, _ map[string]model.Cond) (model.Record, bool, error) {
			return nil, true, checkNotInUse(h.tx, r, m.ID)
		})
		_, refused := errors.AsType[*model.Refusal](err)
		_, inUse := errors.AsType[*InUse](err)
		switch {
		case refused || inUse || err == nil && !ok:
			m.Hold = true
		case err != nil:
			return nil, nil, err
		}
	}
	// a member that stays keeps every member it names: dropping it alone would leave the set open (Reference.drop_refused_closed)
	for stay := true; stay; {
		stay = false
		for _, m := range order {
			if !m.Hold {
				continue
			}
			for _, f := range h.peers[m.Resource].Fields {
				id, _ := m.rec[f.Name].(string)
				if t, named := set[memberKey{f.Target, id}]; f.Type == model.Ref && id != "" && named && !t.Hold {
					t.Hold, stay = true, true
				}
			}
		}
	}
	gone := map[string][]string{}
	for _, m := range order {
		if m.Hold {
			left = append(left, m.Member)
			continue
		}
		r := h.peers[m.Resource]
		if err := releaseFiles(h.tx, r, m.ID, m.rec, h.by); err != nil {
			return nil, nil, err
		}
		gone[m.Resource] = append(gone[m.Resource], m.ID)
		erased = append(erased, m.Member)
	}
	if err := h.tx.EraseSet(gone); err != nil {
		return nil, nil, err
	}
	for _, m := range order {
		if m.Hold {
			continue
		}
		ctx := begin(model.WithActor(h.ctx, model.Actor{Handler: m.Handler}), h.by)
		if err := Emit(ctx, h.tx, h.peers[m.Resource], model.OpErase, "", m.rec, m.rec, h.by); err != nil {
			return nil, nil, err
		}
	}
	return erased, left, nil
}
