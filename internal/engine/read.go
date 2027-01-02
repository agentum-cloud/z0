// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// Get reads the record id of r in a read-only transaction of s. A deleted record is found only when withDeleted says so (a
// hypermedia document offers its restore). The rule is asked about live records first; it is asked about deleted ones only
// for a record found deleted, and a refusal then is not found. When it refuses the live get and withDeleted is set, the
// record is read anyway: a live or missing one is refused as before, a deleted one is decided by the deleted scope alone,
// as a list that includes deleted records decides it, and unless that scope allows it the answer is the same refusal as for
// any other id, so that the refusal does not say whether a deleted record exists. A record outside the scope of the actor is not found, as one that is
// not there.
func Get(ctx context.Context, s model.Store, r model.Resource, id string, withDeleted bool) (rec model.Record, ok bool, err error) {
	rec, ok, _, err = GetExpand(ctx, s, r, id, withDeleted, nil, nil)
	return
}

// GetExpand is Get with the targets of the edges, read in the same transaction (see embed), and with the probe of offers (see
// Offers) on the record and its targets, masked as a get shows them, before a Secret is hidden.
func GetExpand(ctx context.Context, s model.Store, r model.Resource, id string, withDeleted bool, edges []model.Field, offers Offers) (rec model.Record, ok bool, emb Embedded, err error) {
	err = s.View(ctx, func(tx model.Tx) (err error) {
		var shown map[string]model.Cond
		if rec, ok, shown, err = getMask(ctx, tx, r, id, withDeleted); err != nil || !ok {
			return err
		}
		one := []model.Record{rec}
		if err = mask(tx, r, one, shown); err != nil { // before the probe, which reads the masked record as a list's does (a control tells no hidden value), and before embed: a masked edge expands nothing
			return err
		}
		if rec, err = WithWarnings(ctx, tx, r, one[0], rec, shown); err != nil {
			return err
		}
		if r.Review != nil && model.IsLive(rec) {
			rd := &reader{tx: tx, peers: r.Peers}
			if review := r.Review(ctx, rd, request(ctx, r, model.OpGet), questions(ctx, tx, r), rec); review != nil {
				rec = maps.Clone(rec)
				rec["_replacement"] = review
			}
		}
		p := newProber(tx, offers)
		if err = p.record(ctx, r, rec); err != nil {
			return err
		}
		emb, err = embed(ctx, tx, r, []model.Record{rec}, edges, p)
		emb.Denied = p.result()
		if err == nil {
			rec, err = answer(tx, r, rec) // after embed, which reads the edges of rec
		}
		return err
	})
	return
}

// get is Get in the transaction tx, for what "the actor can get this record" means to a write that is refused (see target): ctx says under
// which scope the read is made (readUnder: the write's own, or the token's checked get).
func get(ctx context.Context, tx model.Tx, r model.Resource, id string, withDeleted bool) (rec model.Record, ok bool, err error) {
	rec, ok, _, err = getMask(ctx, tx, r, id, withDeleted)
	return rec, ok, err
}

// getAs is the get of a client of the principal ctx carries, asked inside a hook (model.Getter): the record as that client's get shows it, masked
// and with no Secret. A record the rule refuses is not found, as for a client. An error of the database is the transaction's, for it to run again.
func getAs(ctx context.Context, rd *reader, resource, id string) (map[string]any, bool, error) {
	return shownAs(ctx, rd, resource, id, false, false)
}

func shownAs(ctx context.Context, rd *reader, resource, id string, withDeleted, fill bool) (model.Record, bool, error) {
	r, ok := rd.peers[resource]
	if !ok || r.Judge == nil {
		return nil, false, nil
	}
	rec, ok, shown, err := getMask(withoutChain(ctx), rd.tx, r, id, withDeleted)
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		return nil, false, nil
	}
	if err != nil || !ok {
		rd.fail(err)
		return nil, false, err
	}
	one := []model.Record{rec}
	if err = mask(rd.tx, r, one, shown); err == nil {
		rec, err = answer(rd.tx, r, one[0])
	}
	if err != nil {
		rd.fail(err)
		return nil, false, err
	}
	if fill {
		// Only an unconditional absence means NULL. With a condition the
		// caller cannot distinguish an empty field from a hidden one.
		rec = maps.Clone(rec)
		fillEmpty := func(name string) {
			_, present := rec[name]
			_, conditional := shown[name]
			if !present && !conditional {
				rec[name] = nil
			}
		}
		for _, f := range r.Fields {
			if !f.Secret {
				fillEmpty(f.Name)
			}
		}
		for _, f := range model.SystemFields {
			fillEmpty(f.Name)
		}
	}
	return rec, true, nil
}

// getDeletedAs is getAs for a record live or deleted, the way target judges a restore and an erase (a get that includes deleted records),
// and returns the record as stored: its existence for the principal is what it answers, its fields are core's own to read (a version).
func getDeletedAs(ctx context.Context, rd *reader, resource, id string) (map[string]any, bool, error) {
	r, ok := rd.peers[resource]
	if !ok || r.Judge == nil {
		return nil, false, nil
	}
	rec, ok, _, err := getMask(withoutChain(ctx), rd.tx, r, id, true)
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		return nil, false, nil
	}
	if err != nil || !ok {
		rd.fail(err)
		return nil, false, err
	}
	return rec, true, nil
}

// getMask is get and the field mask of the decision that let the record be read.
func getMask(ctx context.Context, tx model.Tx, r model.Resource, id string, withDeleted bool) (rec model.Record, ok bool, shown map[string]model.Cond, err error) {
	req := request(ctx, r, model.OpGet)
	sc, shown, err := scopeMask(ctx, tx, r, req)
	var refusal error
	if _, refused := errors.AsType[*model.Refusal](err); refused && withDeleted {
		refusal, err = err, nil
	}
	if err != nil {
		return nil, false, nil, err
	}
	if withDeleted {
		rec, ok, err = tx.Get(r.Name, id)
	} else {
		rec, ok, err = GetLive(tx, r.Name, id)
	}
	if err != nil {
		return nil, false, nil, err
	}
	if ok && !model.IsLive(rec) {
		req.IncludeDeleted = true
		sc, shown, err = scopeMask(ctx, tx, r, req)
		if _, refused := errors.AsType[*model.Refusal](err); refused {
			if refusal != nil {
				return nil, false, nil, refusal
			}
			return nil, false, nil, nil
		}
		if err != nil {
			return nil, false, nil, err
		}
		if refusal != nil {
			in, err := model.Matches(tx, sc, rec)
			if err != nil {
				return nil, false, nil, err
			}
			if !in {
				return nil, false, nil, refusal
			}
		}
	} else if refusal != nil {
		return nil, false, nil, refusal
	}
	if ok {
		in, err := model.Matches(tx, sc, rec)
		if err != nil {
			return nil, false, nil, err
		}
		if !in {
			rec, ok = nil, false
		}
	}
	return rec, ok, shown, nil
}

// InvalidCursor is a cursor List cannot continue from.
type InvalidCursor struct{ error }

// List reads one page of r, as q says, in a read-only transaction of s, after the position the cursor holds (none when it
// is ""). The scope of the actor is ANDed to the filters of q, and bound, with them, into the cursor: bound is what a
// cursor made from the page is to be bound to with model.EncodeCursor. A cursor made for other filters, a policy that has
// changed among them, is not valid.
func List(ctx context.Context, s model.Store, r model.Resource, q model.Query, cursor string) (recs []model.Record, bound []model.Where, err error) {
	recs, bound, _, err = ListExpand(ctx, s, r, q, cursor, nil, nil)
	return
}

// ListExpand is List with the targets of the edges of the records of the page, read in the same transaction (see embed). q.Limit
// is one more than the page: the extra record only says there is a next page, so its targets are not read, nor is it probed.
func ListExpand(ctx context.Context, s model.Store, r model.Resource, q model.Query, cursor string, edges []model.Field, offers Offers) (recs []model.Record, bound []model.Where, emb Embedded, err error) {
	err = s.View(ctx, func(tx model.Tx) (err error) {
		req := request(ctx, r, model.OpList)
		req.IncludeDeleted = q.IncludeDeleted
		sc, shown, err := scopeMask(ctx, tx, r, req)
		if err != nil {
			return err
		}
		maskQuery(r, &q, shown) // the client's filters and the sort only: the scope reads the record as stored
		q.Filters = slices.Concat(q.Filters, sc)
		bound = q.Filters
		if cursor != "" {
			pos, err := model.DecodeCursor(cursor, q.SortField, q.SortType, q.Desc, q.Filters)
			if err == nil && pos.Value == nil && q.SortMask == nil { // a NULL position is issued only where the sort field is masked
				err = errors.New("cursor is not valid")
			}
			if err != nil {
				return &InvalidCursor{err}
			}
			q.After = pos
		}
		q.Answer = true
		if recs, err = tx.List(r.Name, q); err != nil {
			return err
		}
		// the store masked the records (Query.Mask): what a get of each shows, the hidden values never read
		defer func() { // after embed and the probe
			model.HideAll(r, recs)
			if err == nil {
				err = withFileMeta(tx, r, recs)
			}
		}()
		page := recs[:min(len(recs), q.Limit-1)]
		p := newProber(tx, offers)
		if err = p.collection(ctx, r); err == nil {
			err = p.records(ctx, r, page, q.Answer)
		}
		if err != nil {
			return err
		}
		if len(edges) > 0 {
			emb, err = embed(ctx, tx, r, page, edges, p)
		}
		emb.Denied, emb.Hidden = p.result(), neverShown(r, shown)
		if err == nil && offers != nil { // the document draws a search control: the choices of its Ref filters
			emb.Picks, err = picks(ctx, tx, r)
		}
		return err
	})
	return
}
