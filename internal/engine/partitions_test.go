// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// listWorld is firms, persons and seats of an app with an entitlement, and a resource `doc` the judge partitions: a create of a doc is asked
// of its rule, which keeps the list of partitions the request carried, so a test reads the list the engine gave it.
type listWorld struct {
	t    *testing.T
	s    model.Store
	rs   []model.Resource
	seen []string // the list of the last rule asked of a doc
	none bool     // that request had no list (PartitionsSet false)

	load    bool     // the rule of a glob asks the loader of the list, as the judge does for a plan that reads it
	loaded  []string // what the loader gave it
	globSet bool     // the list the rule of the last glob was handed (PartitionsSet)
}

// seatReads counts the lists of seats a transaction makes: each read of the list of the partitions is one.
type seatReads struct {
	scratchTx
	n *int
}

// scratchTx is a Tx that keeps the lists of its attempt (the memo of the engine), as the stores' do.
type scratchTx interface {
	model.Tx
	model.Scratcher
}

func (s seatReads) List(resource string, q model.Query) ([]model.Record, error) {
	if resource == "seat" {
		*s.n++
	}
	return s.scratchTx.List(resource, q)
}

func newListWorld(t *testing.T) *listWorld { return newListWorldWith(t, nil) }

// newListWorldWith is the world with a Hook on the seat resource.
func newListWorldWith(t *testing.T, seatHook model.Hook) *listWorld {
	t.Helper()
	w := &listWorld{t: t}
	allow := func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	ref := func(name, target string) model.Field {
		return model.Field{Name: name, Type: model.Ref, Target: target, Immutable: true}
	}
	rs := []model.Resource{
		{Name: "firm", Plural: "firms", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}},
		{Name: "person", Plural: "persons", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}},
		{Name: "seat", Plural: "seats", Fields: []model.Field{ref("user_id", "person"), ref("firm_id", "firm"), {Name: "sponsor_id", Type: model.Ref, Target: "person", Optional: true, Immutable: true}}, Policy: allow, Hook: seatHook,
			Uniques: []model.Unique{{Names: []string{"firm_id", "sponsor_id"}}, {Names: []string{"user_id", "firm_id"}}}, Partition: model.Partition{Kind: model.PartitionGlobal, RootEdge: "firm_id", UserEdge: "user_id"}},
		{Name: "doc", Plural: "docs", Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			w.seen, w.none = req.Partitions, !req.PartitionsSet
			return model.Allow(), nil
		}, Partition: model.Partition{Judged: true}},
		{Name: "glob", Plural: "globs", Policy: func(ctx context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			w.globSet = req.PartitionsSet
			if w.load {
				load := model.PartitionLoaderFrom(ctx)
				if load == nil {
					w.t.Error("the rule of a Global resource was given no loader of the list")
					return model.Deny(), nil
				}
				var err error
				if w.loaded, _, err = load(req); err != nil {
					return model.Deny(), err
				}
			}
			return model.Allow(), nil
		}, Partition: model.Partition{Kind: model.PartitionGlobal}},
	}
	peers := map[string]model.Resource{}
	for _, r := range rs {
		peers[r.Name] = r
	}
	for i := range rs {
		rs[i].Peers = peers
	}
	w.rs, w.s = rs, memstore.New(rs...)
	return w
}

func (w *listWorld) res(name string) model.Resource {
	i := slices.IndexFunc(w.rs, func(r model.Resource) bool { return r.Name == name })
	return w.rs[i]
}

var listAt = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// do runs fn in one transaction as the actor.
func (w *listWorld) do(a model.Actor, fn func(ctx context.Context, tx model.Tx)) {
	w.t.Helper()
	ctx := model.WithActor(w.t.Context(), a)
	if err := w.s.Do(ctx, func(tx model.Tx) error { fn(ctx, tx); return nil }); err != nil {
		w.t.Fatal(err)
	}
}

func (w *listWorld) create(ctx context.Context, tx model.Tx, resource string, rec model.Record) string {
	w.t.Helper()
	out, err := engine.OpCreate(ctx, tx, w.res(resource), rec, model.Stamp{At: listAt, By: model.ActorFrom(ctx).ID})
	if err != nil {
		w.t.Fatalf("create %s: %v", resource, err)
	}
	return out["id"].(string)
}

// list is the list of partitions the engine gives a request of ctx.
func (w *listWorld) list(ctx context.Context, tx model.Tx) []string {
	w.t.Helper()
	w.create(ctx, tx, "doc", model.Record{})
	if w.none {
		w.t.Fatal("the engine gave the rule no list")
	}
	return w.seen
}

// world is two firms and three persons: lan holds A, mai holds A and B, zed none.
func (w *listWorld) world() (a, b, lan, mai, zed string) {
	w.do(model.Actor{ID: "owner"}, func(ctx context.Context, tx model.Tx) {
		a, b = w.create(ctx, tx, "firm", model.Record{}), w.create(ctx, tx, "firm", model.Record{})
		lan, mai, zed = w.create(ctx, tx, "person", model.Record{}), w.create(ctx, tx, "person", model.Record{}), w.create(ctx, tx, "person", model.Record{})
		for _, s := range [][2]string{{lan, a}, {mai, a}, {mai, b}} {
			w.create(ctx, tx, "seat", model.Record{"user_id": s[0], "firm_id": s[1]})
		}
	})
	return
}

// A transaction reads the list of the partitions only when a plan it evaluates reads it: a request on a Global resource of an app that
// partitions makes no read of the seats and its rule is handed no list; a doc the judge partitions makes one. The rule of a Global
// resource whose plan reads the list (an aggregate over a partitioned resource) asks the loader, which gives the asker's list.
func TestAGlobalRequestReadsNoList(t *testing.T) {
	w := newListWorld(t)
	a, _, lan, _, _ := w.world()
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		reads := 0
		counted := seatReads{tx.(scratchTx), &reads}
		w.create(ctx, counted, "glob", model.Record{})
		if reads != 0 || w.globSet {
			t.Errorf("a create on a Global resource read the list %d times (handed to the rule: %v), want none", reads, w.globSet)
		}
		w.create(ctx, counted, "doc", model.Record{})
		if reads != 1 {
			t.Errorf("a create of a doc read the list %d times, want once", reads)
		}
	})
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) { // a new transaction keeps no list
		reads := 0
		w.load = true
		w.create(ctx, seatReads{tx.(scratchTx), &reads}, "glob", model.Record{})
		if reads != 1 || !slices.Equal(w.loaded, []string{a}) {
			t.Errorf("a rule that asked the loader: %d reads, the list %v, want one read of [%s]", reads, w.loaded, a)
		}
	})
}

// C10, C11: the list is the meet of the chain, built from the DISTINCT ids; a member that is no id holds nothing, so the list is empty (and
// not nil); a request with no actor has the empty list.
func TestAChainMemberWithNoIdEmptiesTheList(t *testing.T) {
	w := newListWorld(t)
	a, b, lan, mai, _ := w.world()
	for _, c := range []struct {
		name string
		who  model.Actor
		want []string
	}{
		{"a person of two firms", model.Actor{ID: mai, Kind: model.KindPerson}, sortedPair(a, b)},
		{"an agent for a person: the meet", model.Actor{ID: mai, Kind: model.KindAgent, Via: lan}, []string{a}},
		{"the same account twice is one member", model.Actor{ID: mai, Kind: model.KindAgent, Via: mai}, sortedPair(a, b)},
		{"a member that is no id holds nothing", model.Actor{ID: mai, Kind: model.KindAgent, Via: "cli"}, []string{}},
		{"no actor and no bound: empty", model.Actor{}, []string{}},
	} {
		w.do(c.who, func(ctx context.Context, tx model.Tx) {
			if got := w.list(ctx, tx); got == nil || !slices.Equal(got, c.want) {
				t.Errorf("%s: the list is %#v, want %#v", c.name, got, c.want)
			}
		})
	}
}

func sortedPair(x, y string) []string { return slices.Sorted(slices.Values([]string{x, y})) }

// C13: the list is kept for the attempt and DROPPED by a write of the entitlement, whichever way it goes: a seat written after a read is seen
// by the next read, and a seat deleted after a read is gone from it, in the one transaction.
func TestASeatDeletedAfterAReadInTheTransactionRefusesTheNextItem(t *testing.T) {
	w := newListWorld(t)
	a, _, _, _, zed := w.world()
	w.do(model.Actor{ID: zed, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); len(got) != 0 {
			t.Fatalf("zed holds no seat: the list is %v", got)
		}
		// the owner writes zed's seat in this transaction: the next read of zed's list sees it
		owner := model.WithActor(ctx, model.Actor{ID: "owner"})
		seat := w.create(owner, tx, "seat", model.Record{"user_id": zed, "firm_id": a})
		if got := w.list(ctx, tx); !slices.Equal(got, []string{a}) {
			t.Errorf("a seat written earlier in the transaction: the list is %v, want [%s]", got, a)
		}
		if _, ok, err := engine.OpDelete(owner, tx, w.res("seat"), seat, model.Stamp{At: listAt, By: "owner"}, 0); err != nil || !ok {
			t.Fatalf("delete the seat: %v %v", ok, err)
		}
		if got := w.list(ctx, tx); len(got) != 0 {
			t.Errorf("a seat deleted after a read: the list is %v, want none", got)
		}
	})
}

// The user of the entitlement is the field Entitled names, not the first unique over the root that has two members: a seat that names a sponsor
// beside its user, whose unique over the root and the sponsor is declared first, is the seat of its user alone. Mai holds B and sponsors
// lan's seat in A: her list is [B], lan's is [A], and once mai's own seat is revoked her list is empty, whatever seat names her as sponsor.
func TestTheSponsorOfASeatIsNotItsMember(t *testing.T) {
	w := newListWorld(t)
	var a, b, lan, mai, maiSeat string
	w.do(model.Actor{ID: "owner"}, func(ctx context.Context, tx model.Tx) {
		a, b = w.create(ctx, tx, "firm", model.Record{}), w.create(ctx, tx, "firm", model.Record{})
		lan, mai = w.create(ctx, tx, "person", model.Record{}), w.create(ctx, tx, "person", model.Record{})
		maiSeat = w.create(ctx, tx, "seat", model.Record{"user_id": mai, "firm_id": b})
		w.create(ctx, tx, "seat", model.Record{"user_id": lan, "firm_id": a, "sponsor_id": mai})
	})
	w.do(model.Actor{ID: mai, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); !slices.Equal(got, []string{b}) {
			t.Errorf("mai holds B and sponsors a seat in A: her list is %v, want [%s]", got, b)
		}
	})
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); !slices.Equal(got, []string{a}) {
			t.Errorf("lan's list is %v, want [%s]", got, a)
		}
	})
	w.do(model.Actor{ID: "owner"}, func(ctx context.Context, tx model.Tx) {
		if _, ok, err := engine.OpDelete(ctx, tx, w.res("seat"), maiSeat, model.Stamp{At: listAt, By: "owner"}, 0); err != nil || !ok {
			t.Fatalf("revoke mai's seat: %v %v", ok, err)
		}
	})
	w.do(model.Actor{ID: mai, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); len(got) != 0 {
			t.Errorf("mai's seat is revoked and she sponsors a seat in A: her list is %v, want none", got)
		}
	})
}

// A member of more seats than the cap holds nothing (every request of it is refused, fail closed), and the log says so by name: the one
// who owns the app finds why an account is locked out. A member under the cap is read as before and logs nothing.
func TestAnAccountOverTheSeatCapIsLoggedAndHoldsNothing(t *testing.T) {
	w := newListWorld(t)
	a, _, lan, mai, _ := w.world() // lan holds one seat, mai two
	var logged bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(old)
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(_ context.Context, tx model.Tx) {
		got, err := engine.MeetUpTo(tx, w.res("seat"), "user_id", "firm_id", []string{lan}, 1, 1)
		if err != nil || !slices.Equal(got, []string{a}) || logged.Len() != 0 {
			t.Errorf("a member at the cap: the list is %v (%v), the log %q, want [%s] and no log", got, err, logged.String(), a)
		}
	})
	w.do(model.Actor{ID: mai, Kind: model.KindPerson}, func(_ context.Context, tx model.Tx) {
		got, err := engine.MeetUpTo(tx, w.res("seat"), "user_id", "firm_id", []string{mai}, 1, 1)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("a member over the cap: the list is %#v (%v), want the empty list", got, err)
		}
	})
	if out := logged.String(); !strings.Contains(out, mai) || !strings.Contains(out, "seat") || !strings.Contains(out, "refused") {
		t.Errorf("the log of a member over the cap: %q, want it to name the resource and the member", out)
	}
}

// C14: the memo is keyed by the whole chain and the bound: an agent acting WithPrincipal inside a transaction reads its own list, never
// the one of the person whose list was read before, and a nested write by another actor does not take the list of the actor around it.
func TestAWithPrincipalInsideATransactionReadsItsOwnList(t *testing.T) {
	w := newListWorld(t)
	a, b, lan, mai, _ := w.world()
	w.do(model.Actor{ID: mai, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); !slices.Equal(got, sortedPair(a, b)) {
			t.Fatalf("mai's list is %v", got)
		}
		agent := model.WithActor(ctx, model.Actor{ID: mai, Kind: model.KindAgent, Via: lan})
		if got := w.list(agent, tx); !slices.Equal(got, []string{a}) {
			t.Errorf("an agent of mai for lan reads %v, want [%s]: lan's seats narrow it", got, a)
		}
		svc := model.WithActor(ctx, model.Actor{ID: lan, Kind: model.KindService})
		if got := w.list(svc, tx); !slices.Equal(got, []string{a}) {
			t.Errorf("a service of lan reads %v, want [%s]", got, a)
		}
		if got := w.list(ctx, tx); !slices.Equal(got, sortedPair(a, b)) {
			t.Errorf("mai reads %v again, want her own list", got)
		}
	})
}

// C24: the list holds no NULL (and no empty id): a seat whose root is NULL holds nothing, so the list of its member has the other roots only.
func TestTheListHasNoNull(t *testing.T) {
	w := newListWorld(t)
	a, b, lan, _, _ := w.world()
	w.do(model.Actor{ID: "owner"}, func(ctx context.Context, tx model.Tx) {
		w.create(ctx, tx, "seat", model.Record{"user_id": lan, "firm_id": b})
		seats, err := tx.List("seat", model.Query{Filters: []model.Where{{Field: "firm_id", Type: model.Ref, Cmp: model.Eq, Value: b}, {Field: "user_id", Type: model.Ref, Cmp: model.Eq, Value: lan}}, SortField: "created_at", SortType: model.Time, Limit: 10})
		if err != nil || len(seats) != 1 {
			t.Fatalf("lan's second seat: %v %v", seats, err)
		}
		seat := seats[0]
		seat["firm_id"] = nil // a raw row with no root, which the engine would refuse to write
		if err := tx.Update("seat", seat); err != nil {
			t.Fatalf("null the root: %v", err)
		}
	})
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); !slices.Equal(got, []string{a}) {
			t.Errorf("the list is %#v, want [%s] and no empty member", got, a)
		}
	})
}

// C22: a retried attempt is a new transaction and starts with no list: a seat deleted between two attempts is not seen as held.
func TestARetriedTransactionReadsTheListAgain(t *testing.T) {
	w := newListWorld(t)
	a, _, lan, _, _ := w.world()
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); !slices.Equal(got, []string{a}) {
			t.Fatalf("first attempt: %v", got)
		}
	})
	w.do(model.Actor{ID: "owner"}, func(ctx context.Context, tx model.Tx) {
		seats, err := tx.List("seat", model.Query{Filters: []model.Where{{Field: "user_id", Type: model.Ref, Cmp: model.Eq, Value: lan}}, SortField: "created_at", SortType: model.Time, Limit: 10})
		if err != nil || len(seats) != 1 {
			t.Fatalf("lan's seat: %v %v", seats, err)
		}
		// the seat goes behind the engine's back (a raw update of the row, as another connection's commit would): the engine's own delete
		// drops the lists of its attempt, so only a new attempt that reads again can see it gone
		seat := seats[0]
		seat["deleted_at"] = model.TimeText(listAt)
		if err := tx.Update("seat", seat); err != nil {
			t.Fatalf("delete: %v", err)
		}
	})
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); len(got) != 0 {
			t.Errorf("second attempt: the list is %v, want none (a new transaction keeps nothing)", got)
		}
	})
}

// 15.1, end to end: a Hook that creates a record as a SERVICE, through the engine, in the transaction of a person's write, is judged with the
// service's own list, not the person's, and the person's list is still hers after it.
func TestAHookCreatingAsAServiceJudgesWithTheServicesOwnList(t *testing.T) {
	var (
		w       *listWorld
		tx      model.Tx
		service string
		nested  = []string{"not asked"}
	)
	w = newListWorldWith(t, func(ctx context.Context, _ model.Request, _ map[string]any) error {
		if service == "" {
			return nil
		}
		svc := model.WithActor(ctx, model.Actor{ID: service, Kind: model.KindService})
		_, err := engine.OpCreate(svc, tx, w.res("doc"), model.Record{}, model.Stamp{At: listAt, By: service})
		nested = w.seen
		return err
	})
	a, b, lan, mai, zed := w.world()
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, t2 model.Tx) {
		tx = t2
		if got := w.list(ctx, tx); !slices.Equal(got, []string{a}) { // the person's list is read and kept first
			t.Fatalf("lan's list is %v", got)
		}
		service = mai
		w.create(ctx, tx, "seat", model.Record{"user_id": zed, "firm_id": a}) // the seat's Hook creates a doc as the service of mai
		service = ""
		if !slices.Equal(nested, sortedPair(a, b)) {
			t.Errorf("the doc the Hook created as a service of mai was judged with %v, want mai's own list [%s %s]", nested, a, b)
		}
		if got := w.list(ctx, tx); !slices.Equal(got, []string{a}) {
			t.Errorf("lan's list after the Hook's write is %v, want [%s]", got, a)
		}
	})
}

// docOfHook is a seat Hook that asks, while armed, for a doc to be created as the actor of the write: the doc is judged after the seat is
// stored and before the seat's own operation returns, which is where a list kept from before the write would be read.
func docOfHook(armed *bool) model.Hook {
	return func(ctx context.Context, _ model.Request, _ map[string]any) error {
		if !*armed {
			return nil
		}
		_, err := model.WriterFrom(ctx).Create("doc", map[string]any{})
		return err
	}
}

// Plan 17: the list is dropped AT the write of the entitlement, not when its operation returns. A Hook of the seat resource that creates
// a record in the partition whose seat was just revoked in the SAME write is judged with the list that no longer holds it, and a Hook
// after a grant sees the new seat.
func TestAHookOfTheSeatSeesTheListAfterThatWrite(t *testing.T) {
	armed := false
	w := newListWorldWith(t, docOfHook(&armed))
	a, _, lan, _, zed := w.world()
	stamp := func(by string) model.Stamp { return model.Stamp{At: listAt, By: by} }
	w.do(model.Actor{ID: lan, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		if got := w.list(ctx, tx); !slices.Equal(got, []string{a}) { // the list is read, and kept for the attempt
			t.Fatalf("lan's list is %v", got)
		}
		seats, err := tx.List("seat", model.Query{Filters: []model.Where{{Field: "user_id", Type: model.Ref, Cmp: model.Eq, Value: lan}}, SortField: "created_at", SortType: model.Time, Limit: 10})
		if err != nil || len(seats) != 1 {
			t.Fatalf("lan's seat: %v %v", seats, err)
		}
		armed, w.seen = true, []string{"not asked"}
		if _, ok, err := engine.OpDelete(ctx, tx, w.res("seat"), seats[0]["id"].(string), stamp(lan), 0); err != nil || !ok {
			t.Fatalf("revoke: %v %v", ok, err)
		}
		if len(w.seen) != 0 {
			t.Errorf("a Hook of the revoked seat creates a doc: the list it was judged with is %v, want none", w.seen)
		}
	})
	w.do(model.Actor{ID: zed, Kind: model.KindPerson}, func(ctx context.Context, tx model.Tx) {
		armed = false
		if got := w.list(ctx, tx); len(got) != 0 {
			t.Fatalf("zed holds no seat: the list is %v", got)
		}
		armed, w.seen = true, []string{"not asked"}
		w.create(ctx, tx, "seat", model.Record{"user_id": zed, "firm_id": a})
		if !slices.Equal(w.seen, []string{a}) {
			t.Errorf("a Hook of the granted seat creates a doc: the list it was judged with is %v, want [%s]", w.seen, a)
		}
	})
}
