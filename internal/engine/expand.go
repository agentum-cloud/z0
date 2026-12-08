// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// Embedded is what ?expand= adds to a read: the target records of the expanded edges, by the name of the edge and then the id
// of the target. A target that is not in it is left out: the actor cannot get it, it is deleted, or the edge is null. Rows is how
// many of the first records of the read have every target read: a store stops a read at 8 MiB, so the targets of a page of large
// ones are not all read, and the page ends before the first record whose target is not (at least one record is kept).
//
// Denied is what the probe found (see Offers) for the records of the read and for these targets. Hidden is the fields of a list the actor's
// rows show on no record: the search control does not offer a prefix on them. Picks is the targets of the Ref filters of the list that the actor
// can list, by resource name (a target that is not in it offers no choices), and whether it shows them the Title of the target on some record: a
// Title shown on none offers no search by it. It is read only when offers is given, for a document with controls.
type Embedded struct {
	Targets map[string]map[string]model.Record
	Rows    int
	Denied  Denied
	Hidden  map[string]bool
	Picks   map[string]bool
}

// picks asks, for each target of a Ref filter of r, the list of the target as a client that follows the options of the search control would: a
// refusal (a denial, an error of the rule, a token without the scope, none while another resource has one) leaves the target out. Its value
// is whether the list can show the Title of the target on some record (not neverShown): a Title hidden on every record is not offered as a
// search. A Title hidden on some records stays offered: a prefix search finds only the records that show it.
func picks(ctx context.Context, tx model.Tx, r model.Resource) (map[string]bool, error) {
	out := map[string]bool{}
	for _, f := range r.Fields {
		t, ok := r.Peers[f.Target]
		if _, done := out[f.Target]; f.Type != model.Ref || !f.Filter || !ok || done {
			continue
		}
		t.Peers = r.Peers // a peer has none of its own
		_, can, shown, err := canDo(ctx, tx, t, model.OpList)
		if err != nil {
			return nil, err
		}
		if !can {
			continue
		}
		title, _ := model.TitleSearch(t)
		out[f.Target] = !neverShown(t, shown)[title] // a condition on the record keeps it: the prefix search finds only what the mask shows
	}
	return out, nil
}

// embed reads the targets of edges for recs (at most model.MaxLimit records), in the transaction tx of the read. Each edge
// is asked as check A asks a target (canGet): the get scope of the TARGET's resource, once, never the source's scope or the
// list scope. Its targets are read in one query: the distinct ids of recs, AND that scope; deleted records are not read. The
// query is read once, whatever the store gave (it cuts at 8 MiB, as a list does): a record whose target is not among them is
// not read at all, and the read costs about two pages, not the sum of the targets. A rule that refuses (a denial, an error, a
// panic, none while another resource has one) leaves the edge out, as does a target the scope hides; only an error of the
// database is an error.
func embed(ctx context.Context, tx model.Tx, r model.Resource, recs []model.Record, edges []model.Field, p *prober) (Embedded, error) {
	if len(edges) == 0 {
		return Embedded{}, nil
	}
	out := Embedded{Targets: map[string]map[string]model.Record{}, Rows: len(recs)}
	for _, f := range edges {
		t := r.Peers[f.Target]
		t.Peers = r.Peers // a peer has none of its own
		fs, can, shown, err := canGet(ctx, tx, t)
		if err != nil {
			return Embedded{}, err
		}
		got := map[string]model.Record{}
		out.Targets[model.EdgeName(f)] = got
		if !can {
			continue
		}
		var ids []string
		for _, rec := range recs {
			if id, _ := rec[f.Name].(string); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		read := func(ids []string) ([]model.Record, error) {
			vals := make([]any, len(ids))
			for i, id := range ids {
				vals[i] = id
			}
			return tx.List(t.Name, model.Query{
				Filters:   slices.Concat([]model.Where{{Field: "id", Type: model.Ref, Cmp: model.In, Value: vals}}, fs),
				SortField: "created_at", SortType: model.Time, Limit: len(ids), Answer: true, Mask: maskOf(t, shown),
			})
		}
		if len(ids) == 0 {
			continue
		}
		found, err := read(ids)
		if err != nil {
			return Embedded{}, err
		}
		if err := p.records(ctx, t, found, true); err != nil { // masked by the store (what a get of it shows), before its Secrets are hidden
			return Embedded{}, err
		}
		model.HideAll(t, found) // the target's own Secret set, before the weight is taken: the weight decides the page
		if err := withFileMeta(tx, t, found); err != nil {
			return Embedded{}, err
		}
		for _, rec := range found {
			id, _ := rec["id"].(string)
			got[id] = rec
		}
		if len(found) == len(ids) || listSize(found) <= model.PageBytes { // all read, or the rest is hidden or deleted
			continue
		}
		// the store cut the read: the first record keeps its target, read alone (at most one record), and a record whose
		// target was not read ends the page
		if first, _ := recs[0][f.Name].(string); first != "" && got[first] == nil {
			one, err := read([]string{first})
			if err != nil {
				return Embedded{}, err
			}
			if err := p.records(ctx, t, one, true); err != nil {
				return Embedded{}, err
			}
			for _, rec := range one {
				if got[first], err = answer(tx, t, rec); err != nil {
					return Embedded{}, err
				}
			}
		}
		for i, rec := range recs {
			if id, _ := rec[f.Name].(string); i > 0 && id != "" && got[id] == nil {
				out.Rows = min(out.Rows, i)
				break
			}
		}
	}
	out.Rows = max(out.Rows, min(1, len(recs)))
	return out, nil
}
