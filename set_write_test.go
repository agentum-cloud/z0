// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/engine"
)

// The writes over a set (story 18.7, SetWrite): Tx.DeleteWhere and Tx.PatchWhere.

// A Tote is a record of the set writes' tests: title is what the rows and the filters read, rank a field the rows of toteMaskRows hide on a shut
// tote, peer an edge to another tote (check B of a set). Its Hook refuses the delete of a tote titled "hooked", and the delete of a tote titled
// "pair" that is the last live one of its title: a Hook that reads other members, which a set judges on its snapshot (R-1).
type Tote struct{ Schema }

func (Tote) Fields() []Field {
	return []Field{String("title").MaxLen(20).Filter(), Int("rank").Optional().Filter(), String("note").MaxLen(20).Optional().Filter(), Text("blob").Optional()}
}
func (Tote) Edges() []Edge { return []Edge{To("peer", Tote{}).Optional()} }
func (Tote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpDelete {
			return nil
		}
		switch rec["title"] {
		case "hooked":
			return errors.New("a hooked tote stays")
		case "pair":
			same, err := ReaderFrom(ctx).List("tote", 2, Eq("title", "pair"))
			if err != nil {
				return err
			}
			if len(same) < 2 {
				return errors.New("the last pair stays")
			}
		}
		return nil
	}
}

// A Rib is a cascade child of a tote, and of a second one (other): a rib both of whose totes are members of one set delete is written once. A
// rib may hang below another (up), a cascade too: a chain of them passes the depth bound.
type Rib struct{ Schema }

func (Rib) Fields() []Field {
	return []Field{String("label").MaxLen(20).Optional(), Text("blob").Optional()}
}
func (Rib) Edges() []Edge {
	return []Edge{To("tote", Tote{}).Cascade().Ref("ribs"), To("other", Tote{}).Optional().Cascade().Ref("other_ribs"),
		To("up", Rib{}).Optional().Cascade().Ref("downs")}
}

const (
	toteLocked = `{"key":"locked","when":{"all":[{"field":"$request.action","in":["delete","patch"]},{"field":"title","eq":"locked"}]},"then":{"effect":"deny"}}`
	ribStuck   = `{"key":"stuck","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"label","eq":"stuck"}]},"then":{"effect":"deny"}}`
	// the rows of the mask world: a person writes every tote; a person reads an open tote whole and a shut one without its rank; nobody reads a
	// tote of any other title; the handler set_mod deletes the open ones only
	toteWrites    = `{"key":"write","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["create","delete","patch"]}]},"then":{"effect":"allow"}}`
	toteReadsOpen = `{"key":"read-open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","rank","note","peer_id"]}}`
	toteReadsShut = `{"key":"read-shut","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"shut"}]},"then":{"effect":"allow","fields":["title","note","peer_id"]}}`
	toteModOpen   = `{"key":"mod","when":{"all":[{"field":"$request.handler","eq":"set_mod"},{"field":"$request.action","eq":"delete"},{"field":"title","eq":"open"}]},"then":{"effect":"allow"}}`
)

// setApp is an app of Tote and Rib on a scratch database under the rows given (tote's and rib's), with the handler set_watch, which gives
// every write of both an outbox row, and the handler set_mod, a name the rows may give writes to; inputs are the inputs of tote's table. It answers
// the app's context, the pool and set_mod.
func setApp(t *testing.T, tote, rib []string, inputs ...string) (context.Context, *pgxpool.Pool, Handler) {
	t.Helper()
	tbl := func(res string, rows []string) string {
		in := ""
		if res == "tote" {
			in = `"inputs":[` + strings.Join(inputs, ",") + `],`
		}
		return `{"name":"t-` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY",` + in + `"outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
	}
	_, watch := plugHandler(Handler{Name: "set_watch", Resources: []string{"tote", "rib"}, Func: func(context.Context, http.Handler, Event) error { return nil }})
	mod, modOpt := plugHandler(Handler{Name: "set_mod"})
	schemas := []Interface{Tote{}, Rib{}}
	opts := []Option{WithSeed([]byte(`[` + tbl("tote", tote) + `,` + tbl("rib", rib) + `]`)), watch, modOpt}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, opts...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	pool, err := pgxpool.New(context.Background(), fromDDL(t, out.String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := newEnv(processEnv(opts), schemas, append([]Option{WithPool(pool), quick}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a.carry(t.Context()), pool, mod
}

// totes makes, as ann in one Do, a tote of each body and answers their ids in that order.
func totes(t *testing.T, ctx context.Context, bodies ...map[string]any) []string {
	t.Helper()
	ids := make([]string, len(bodies))
	if err := Do(ctx, As(ann), func(tx Tx) error {
		for i, b := range bodies {
			rec, err := tx.Create("tote", b)
			if err != nil {
				return err
			}
			ids[i], _ = rec["id"].(string)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return ids
}

// numberOf is the number SQL q answers on pool.
func numberOf(t *testing.T, pool *pgxpool.Pool, q string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// liveTotes is the titles of the live totes, sorted with their rank.
func liveTotes(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(title || ':' || coalesce(rank::text, '-') || ':' || coalesce(note, '-'), ' ' ORDER BY title, rank, note), '') FROM totes WHERE deleted_at IS NULL`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// Go-must 1 (SetWrite.members_are_list, members_noninterference): the members are what the writer's list with the filter returns. A filter on a field
// the writer's mask hides reads it as empty (the shut tote of rank 7 is no member of rank >= 5, whatever its rank), a tote the get rule hides is
// never written, and the answer counts the members; a patch over a set takes the same members.
func TestASetWriteTakesTheListOfItsFilter(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{toteWrites, toteReadsOpen, toteReadsShut}, []string{allowRow})
	totes(t, ctx, map[string]any{"title": "open", "rank": 7}, map[string]any{"title": "open", "rank": 1}, map[string]any{"title": "shut", "rank": 7},
		map[string]any{"title": "hidden", "rank": 7})
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Gte("rank", 5)); return err }); err != nil || n != 1 {
		t.Fatalf("the delete of rank >= 5: %d %v, want the one open tote", n, err)
	}
	if got := liveTotes(t, pool); got != "hidden:7:- open:1:- shut:7:-" {
		t.Errorf("live after the delete: %q", got)
	}
	if err := Do(ctx, As(ann), func(tx Tx) (err error) {
		n, err = tx.PatchWhere("tote", map[string]any{"note": "seen"}, Any(Eq("title", "shut"), Eq("title", "hidden")))
		return err
	}); err != nil || n != 1 {
		t.Fatalf("the patch of the shut and the hidden: %d %v, want the shut one", n, err)
	}
	if got := liveTotes(t, pool); got != "hidden:7:- open:1:- shut:7:seen" {
		t.Errorf("live after the patch: %q", got)
	}
}

// SetWrite.handler_set_exact (byList false: nothing leaks to a handler's code): a handler's set is every matching record as stored, and one its rows
// do not let it delete refuses the whole, nothing written; the set its rows admit goes.
func TestAHandlersSetIsEveryMatchOrNothing(t *testing.T) {
	t.Parallel()
	ctx, pool, mod := setApp(t, []string{toteWrites, toteReadsOpen, toteReadsShut, toteModOpen}, []string{allowRow})
	totes(t, ctx, map[string]any{"title": "open", "note": "h"}, map[string]any{"title": "shut", "note": "h"})
	refusedN := -1
	err := Do(ctx, AsHandler(mod), func(tx Tx) (err error) { refusedN, err = tx.DeleteWhere("tote", Eq("note", "h")); return err })
	if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) || refusedN != 0 {
		t.Errorf("a handler's set with a match its rows refuse: %d %v, want 0 and refused", refusedN, err)
	}
	if got := liveTotes(t, pool); got != "open:-:h shut:-:h" {
		t.Errorf("live after the refused set: %q", got)
	}
	var n int
	if err := Do(ctx, AsHandler(mod), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Eq("title", "open")); return err }); err != nil || n != 1 {
		t.Errorf("a handler's set its rows admit: %d %v", n, err)
	}
}

// Go-must 2 (SetWrite.set_is_each): every member is judged as its own delete or patch is, before any write, and one refusal refuses the whole: a
// row (a locked tote), the Hook (a hooked tote), a cascade child whose row refuses (a stuck rib) and the depth bound (a chain of five ribs below
// the third tote, one level past maxDepth; its ribs name a tote outside the set): nothing is written, no outbox row.
func TestASetWriteRefusedForOneMemberWritesNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		third map[string]any
		ribs  []string // the labels of a chain of ribs below the third tote, the first its child, each next one below the last
	}{
		{"a row", map[string]any{"title": "locked", "note": "batch"}, nil},
		{"the hook", map[string]any{"title": "hooked", "note": "batch"}, nil},
		{"a child's row", map[string]any{"title": "box", "note": "batch"}, []string{"stuck"}},
		{"the bound", map[string]any{"title": "box", "note": "batch"}, []string{"1", "2", "3", "4", "5"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx, pool, _ := setApp(t, []string{allowRow, toteLocked}, []string{allowRow, ribStuck})
			ids := totes(t, ctx, map[string]any{"title": "box", "note": "batch"}, map[string]any{"title": "box", "note": "batch"}, c.third, map[string]any{"title": "home"})
			if err := Do(ctx, As(ann), func(tx Tx) error {
				up := ""
				for _, label := range c.ribs {
					rib := map[string]any{"tote_id": ids[2], "label": label}
					if up != "" { // below the last rib, and of the home tote, so the third tote reaches it through the chain alone
						rib = map[string]any{"tote_id": ids[3], "up_id": up, "label": label}
					}
					rec, err := tx.Create("rib", rib)
					if err != nil {
						return err
					}
					up, _ = rec["id"].(string)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before := liveTotes(t, pool)
			err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.DeleteWhere("tote", Eq("note", "batch")); return err })
			if ref, deep := errors.AsType[*engine.Referenced](err); err == nil || c.name == "the bound" && (!deep || !ref.Cascade) {
				t.Errorf("the delete of a set with a refused member: %v, want refused (the bound: 409 referenced, nested too deep)", err)
			}
			if c.name == "a row" {
				if err := Do(ctx, As(ann), func(tx Tx) error {
					_, err := tx.PatchWhere("tote", map[string]any{"note": "moved"}, Eq("note", "batch"))
					return err
				}); err == nil {
					t.Error("the patch of a set with a refused member committed")
				}
			}
			if got := liveTotes(t, pool); got != before {
				t.Errorf("live after the refusal: %q, want %q", got, before)
			}
			if n := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE op IN ('delete', 'patch')`); n != 0 {
				t.Errorf("%d outbox rows of a refused set", n)
			}
		})
	}
}

// R-1 (SetWrite Go-must 2): the members are judged on the statement's snapshot, before any of them is written: a Hook that keeps the last tote of
// its title lets a set of the two go, where the same deletes one by one refuse the second.
func TestASetIsJudgedOnItsSnapshot(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	ids := totes(t, ctx, map[string]any{"title": "pair"}, map[string]any{"title": "pair"})
	err := Do(ctx, As(ann), func(tx Tx) error {
		for _, id := range ids {
			if _, err := tx.Delete("tote", id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		t.Fatal("the deletes one by one of the last two of a title committed: the control proves nothing")
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Eq("title", "pair")); return err }); err != nil || n != 2 {
		t.Errorf("the set of the two: %d %v", n, err)
	}
	if got := liveTotes(t, pool); got != "" {
		t.Errorf("live after the set: %q", got)
	}
}

// R-1 with a rule (SetWrite Go-must 2: a count of the rule over the same table, "not the user's last grant" over a set of two): the row keeps the
// last live tote titled "last"; the deletes one by one refuse the second, and the set of the two, each judged on the snapshot where the other is
// live, goes.
func TestARuleOverTheSameTableJudgesASetOnItsSnapshot(t *testing.T) {
	t.Parallel()
	others := `{"name":"others","value":{"count":{"resource":"tote","where":{"all":[{"field":"title","eq":"last"},{"field":"id","ne":{"ref":"$record.id"}}]}}}}`
	keepLast := `{"key":"keep-last","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"title","eq":"last"},{"field":"$input.others","eq":0}]},"then":{"effect":"deny"}}`
	ctx, pool, _ := setApp(t, []string{allowRow, keepLast}, []string{allowRow}, others)
	ids := totes(t, ctx, map[string]any{"title": "last"}, map[string]any{"title": "last"})
	err := Do(ctx, As(ann), func(tx Tx) error {
		for _, id := range ids {
			if _, err := tx.Delete("tote", id); err != nil {
				return err
			}
		}
		return nil
	})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("the deletes one by one of the last two: %v, want ErrForbidden: the control proves nothing", err)
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Eq("title", "last")); return err }); err != nil || n != 2 {
		t.Errorf("the set of the two: %d %v", n, err)
	}
	if got := liveTotes(t, pool); got != "" {
		t.Errorf("live after the set: %q", got)
	}
}

// M1 (SetWrite.handler_set_exact, Reference.cascade_is_chain): a set and a cascade go whole past the 8 MiB at which the store cuts a page: 600 totes
// of 20 KB, and 600 ribs of 20 KB below one tote, are each more than one page cut short by its bytes; every match is deleted and none stays live.
func TestASetAndACascadeOfLargeRecordsGoWhole(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	parent := totes(t, ctx, map[string]any{"title": "parent"})[0]
	for _, q := range []string{
		`INSERT INTO totes (id, version, created_at, updated_at, title, blob) SELECT gen_random_uuid(), 1, now(), now(), 'big', repeat('x', 20000) FROM generate_series(1, 600)`,
		`INSERT INTO ribs (id, version, created_at, updated_at, tote_id, blob) SELECT gen_random_uuid(), 1, now(), now(), '` + parent + `', repeat('x', 20000) FROM generate_series(1, 600)`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Eq("title", "big")); return err }); err != nil || n != 600 {
		t.Errorf("the set of 600 large totes: %d %v, want 600", n, err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("tote", parent); return err }); err != nil {
		t.Errorf("the delete of a tote with 600 large ribs: %v", err)
	}
	if live := numberOf(t, pool, `SELECT (SELECT count(*) FROM totes WHERE deleted_at IS NULL) + (SELECT count(*) FROM ribs WHERE deleted_at IS NULL)`); live != 0 {
		t.Errorf("%d totes and ribs live", live)
	}
}

// Go-must 3 (SetWrite.set_is_each, two_cycle_set_passes; check B once for the set): two members that name each other go together, where either
// alone is 409 referenced; a member a live record outside the set names refuses the whole set with 409 referenced, nothing deleted.
func TestCheckBIsJudgedOnceForTheSet(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	ring := totes(t, ctx, map[string]any{"title": "ring"}, map[string]any{"title": "ring"})
	held := totes(t, ctx, map[string]any{"title": "held"}, map[string]any{"title": "held"})
	if err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Patch("tote", ring[0], map[string]any{"peer_id": ring[1]}); err != nil {
			return err
		}
		if _, err := tx.Patch("tote", ring[1], map[string]any{"peer_id": ring[0]}); err != nil {
			return err
		}
		_, err := tx.Create("tote", map[string]any{"title": "keeper", "peer_id": held[1]})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("tote", ring[0]); return err }); err == nil {
		t.Fatal("the delete of one of the ring alone committed: the control proves nothing")
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Eq("title", "ring")); return err }); err != nil || n != 2 {
		t.Errorf("the set of two that name each other: %d %v", n, err)
	}
	err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.DeleteWhere("tote", Eq("title", "held")); return err })
	if _, ok := errors.AsType[*engine.Referenced](err); !ok {
		t.Errorf("a set a live record outside names: %v, want 409 referenced", err)
	}
	if got := liveTotes(t, pool); got != "held:-:- held:-:- keeper:-:-" {
		t.Errorf("live after the sets: %q", got)
	}
}

// Go-must 4 and 5 (SetWrite.dup_child_one_event, the answer): a rib both of whose totes are members is deleted once with one event, a rib of one
// member once too, and the answer counts the two totes, never their children.
func TestARecordTwoMembersReachIsWrittenOnce(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	ids := totes(t, ctx, map[string]any{"title": "two"}, map[string]any{"title": "two"})
	if err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Create("rib", map[string]any{"tote_id": ids[0], "other_id": ids[1], "label": "shared"}); err != nil {
			return err
		}
		_, err := tx.Create("rib", map[string]any{"tote_id": ids[0], "label": "own"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Eq("title", "two")); return err }); err != nil || n != 2 {
		t.Fatalf("the set: %d %v, want the 2 totes", n, err)
	}
	if live := numberOf(t, pool, `SELECT count(*) FROM ribs WHERE deleted_at IS NULL`); live != 0 {
		t.Errorf("%d ribs live", live)
	}
	if e := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'rib' AND op = 'delete'`); e != 2 {
		t.Errorf("%d delete events of the ribs, want 2 (the shared one once)", e)
	}
	if e := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'tote' AND op = 'delete'`); e != 2 {
		t.Errorf("%d delete events of the totes, want 2", e)
	}
}

// Go-must 6 and 7 (no cap of writes; one SERIALIZABLE transaction): 5,000 members, five times the thousand writes of a Do, are deleted by one
// call in one transaction: one event each, all of one request.
func TestASetOf5000IsOneWrite(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	if _, err := pool.Exec(t.Context(), `INSERT INTO totes (id, version, created_at, updated_at, title) SELECT gen_random_uuid(), 1, now(), now(), 'bulk' FROM generate_series(1, 5000)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("tote", Eq("title", "bulk")); return err }); err != nil || n != 5000 {
		t.Fatalf("the set of 5,000: %d %v", n, err)
	}
	if live := numberOf(t, pool, `SELECT count(*) FROM totes WHERE deleted_at IS NULL`); live != 0 {
		t.Errorf("%d totes live", live)
	}
	if e, r := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'tote' AND op = 'delete'`), numberOf(t, pool, `SELECT count(DISTINCT request_id) FROM z0_outbox WHERE resource = 'tote' AND op = 'delete'`); e != 5000 || r != 1 {
		t.Errorf("%d delete events in %d requests, want 5000 in one", e, r)
	}
}
