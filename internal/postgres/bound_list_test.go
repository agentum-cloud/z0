// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// A list of values that names no record is asked once and bound as the values of an IN (RT89 Q1): the three values of the subquery it
// replaces, over every K3 case. Over a list that cannot be computed it is NULL (so a Not of it is NULL, not TRUE), over none FALSE (TRUE for a
// not in), a NULL column beside a list is NULL, and the deny side of an Unless (threeValuesOf) reads the same. The Go check is the reference.
func TestABoundListAnswersAsTheSubqueryDid(t *testing.T) {
	t.Parallel()
	block := model.Resource{Name: "block", Plural: "blocks", Fields: []model.Field{{Name: "who", Type: model.String, Optional: true}, {Name: "tag", Type: model.String}}}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "owner", Type: model.String, Optional: true}}}
	doc.Peers = map[string]model.Resource{"block": block}
	s := newStore(t, []model.Resource{block, doc}).(*postgres.Store)
	insert(t, s, "block", 1, model.Record{"who": "ann", "tag": "x"})
	insert(t, s, "block", 2, model.Record{"who": "bob", "tag": "x"})
	insert(t, s, "block", 3, model.Record{"who": nil, "tag": "y"}) // a who that is NULL: a where on who cannot be computed
	for i, owner := range []any{"ann", "bob", "cid", nil} {
		insert(t, s, "doc", i+1, model.Record{"owner": owner})
	}
	rows := map[string][]model.Record{}
	for _, r := range []string{"block", "doc"} {
		rows[r] = list(t, s, r, model.Query{SortField: "created_at", SortType: model.Time, Limit: 100})
	}
	values := func(where model.Cond) *model.Expr {
		return &model.Expr{Op: model.ExprValues, Resource: "block", Field: "who", Conds: []model.Cond{where}}
	}
	listed, empty, unknown := values(model.CondEq("tag", "x")), values(model.CondEq("tag", "none")), values(model.CondEq("who", "ann"))
	in := func(cmp model.Cmp, l *model.Expr) model.Cond { return model.CondExpr("owner", nil, cmp, l) }
	T, F, U := model.TriTrue, model.TriFalse, model.TriUnknown
	for _, c := range []struct {
		name string
		cond model.Cond
		want [4]model.Tri // the docs of ann, bob, cid and no owner
	}{
		{"in a list", in(model.In, listed), [4]model.Tri{T, T, F, U}},
		{"not in a list", in(model.NotIn, listed), [4]model.Tri{F, F, T, U}},
		{"in none: FALSE, a NULL column too", in(model.In, empty), [4]model.Tri{F, F, F, F}},
		{"not in none: TRUE, a NULL column too", in(model.NotIn, empty), [4]model.Tri{T, T, T, T}},
		{"in a list that cannot be computed", in(model.In, unknown), [4]model.Tri{U, U, U, U}},
		{"not in a list that cannot be computed", in(model.NotIn, unknown), [4]model.Tri{U, U, U, U}},
		{"not (in none)", model.CondNot(in(model.In, empty)), [4]model.Tri{T, T, T, T}},
		{"not (in a list that cannot be computed)", model.CondNot(in(model.In, unknown)), [4]model.Tri{U, U, U, U}},
		{"not (not in a list)", model.CondNot(in(model.NotIn, listed)), [4]model.Tri{T, T, F, U}},
	} {
		ws, err := doc.Scope([]model.Cond{c.cond})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := threeValuesOf(t, s, rows, "doc", ws[0], c.name)
		for i, rec := range rows["doc"] {
			if got[rec["id"].(string)] != c.want[i] {
				t.Errorf("%s: the doc of %v is %v, want %v", c.name, rec["owner"], got[rec["id"].(string)], c.want[i])
			}
		}
	}
	ws, err := doc.Scope([]model.Cond{in(model.In, listed)})
	if err != nil {
		t.Fatal(err)
	}
	if _, sql, _ := listPlan(t, s, ws); !strings.Contains(sql, `"owner" IN ($`) || strings.Contains(sql, "(SELECT") {
		t.Errorf("the list is not bound as values:\n%s", sql)
	}
}

var sharedBuffers = regexp.MustCompile(`Buffers: shared (?:hit=(\d+))?(?: ?read=(\d+))?`)

// The work bound of a scoped list (RT89 Q1): with each branch's column indexed, B's page of an OR of two lists reads the same buffers
// beside 10,000 rows of A as beside none, within the descent of an index, not the table. The values of a branch are bound, so PostgreSQL
// answers each by its own index (BitmapOr); a subquery had no estimate, and the walk of the newest-first index read every row of A.
func TestAScopedListReadsNoMoreBuffersBesideTenThousandRowsOfAnother(t *testing.T) {
	t.Parallel()
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{{Name: "user", Type: model.String, MaxLength: 50, Filter: true}, {Name: "org", Type: model.String, MaxLength: 50, Filter: true}}}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "org", Type: model.String, MaxLength: 50, Filter: true}, {Name: "owner", Type: model.String, MaxLength: 50, Filter: true}}}
	doc.Peers = map[string]model.Resource{"member": member}
	s := newStore(t, []model.Resource{member, doc}).(*postgres.Store)
	add := func(resource string, rec model.Record) {
		t.Helper()
		if err := s.Do(t.Context(), func(tx model.Tx) error { return tx.Insert(resource, model.NewRecord(rec, model.Stamp{})) }); err != nil {
			t.Fatal(err)
		}
	}
	add("member", model.Record{"user": "ub", "org": "ob"})
	add("member", model.Record{"user": "ub2", "org": "ob"})
	for _, owner := range []string{"ub", "ub2", "other"} {
		add("doc", model.Record{"org": "ob", "owner": owner})
	}
	orgs := &model.Expr{Op: model.ExprValues, Resource: "member", Field: "org", Conds: []model.Cond{model.CondEq("user", "ub")}}
	peers := &model.Expr{Op: model.ExprValues, Resource: "member", Field: "user", Conds: []model.Cond{model.CondEq("org", "ob")}}
	ws, err := doc.Scope([]model.Cond{model.CondAny(model.CondExpr("org", nil, model.In, orgs), model.CondExpr("owner", nil, model.In, peers))})
	if err != nil {
		t.Fatal(err)
	}
	q := model.Query{Filters: ws, SortField: "created_at", SortType: model.Time, Desc: true, Limit: 26}
	buffers := func() (n int) {
		t.Helper()
		err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
			sql, args, err := s.ListSQLForTest(t.Context(), tx, "doc", q)
			if err != nil {
				return err
			}
			rows, err := tx.Query(t.Context(), "EXPLAIN (ANALYZE, BUFFERS) "+sql, args...)
			if err != nil {
				return err
			}
			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			for _, l := range lines {
				if m := sharedBuffers.FindStringSubmatch(l); m != nil { // the first line is the plan's top node: its whole subtree
					for _, x := range m[1:] {
						v, _ := strconv.Atoi(x)
						n += v
					}
					return err
				}
			}
			return fmt.Errorf("no Buffers line in the plan:\n%s", strings.Join(lines, "\n"))
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	analyze := func() {
		t.Helper()
		if err := s.RunForTest(t.Context(), func(tx pgx.Tx) error { _, err := tx.Exec(t.Context(), "ANALYZE docs"); return err }); err != nil {
			t.Fatal(err)
		}
	}
	analyze()
	alone := buffers()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for i := range 10000 {
			if err := tx.Insert("doc", model.NewRecord(model.Record{"org": "oa", "owner": "a" + strconv.Itoa(i%50)}, model.Stamp{})); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	analyze()
	beside := buffers()
	t.Logf("buffers of B's page: %d alone, %d beside 10,000 rows of A", alone, beside)
	if beside > alone+10 {
		t.Errorf("B's page reads %d buffers beside 10,000 rows of A, %d alone: it reads the table", beside, alone)
	}
}

func memberRes() (model.Resource, model.Resource) {
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{{Name: "user", Type: model.String, MaxLength: 50, Filter: true}, {Name: "org", Type: model.String, MaxLength: 50, Filter: true}}}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "owner", Type: model.String, MaxLength: 50, Filter: true}}}
	doc.Peers = map[string]model.Resource{"member": member}
	return member, doc
}

func addAll(t *testing.T, s *postgres.Store, resource string, recs ...model.Record) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for _, r := range recs {
			if err := tx.Insert(resource, model.NewRecord(r, model.Stamp{})); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func owners(t *testing.T, s *postgres.Store, ws []model.Where) []string {
	t.Helper()
	var out []string
	for _, r := range list(t, s, "doc", model.Query{Filters: ws, SortField: "owner", SortType: model.String, Limit: 100}) {
		out = append(out, r["owner"].(string))
	}
	return out
}

// A list past MaxIn keeps the subquery (G18 M1): the probe reads at most MaxIn+1 members whatever the size of the set, so a very large set
// is never moved to Go, and the List answers as before.
func TestAListPastMaxInIsProbedByAtMostMaxInPlusOneAndKeepsTheSubquery(t *testing.T) {
	t.Parallel()
	member, doc := memberRes()
	s := newStore(t, []model.Resource{member, doc}).(*postgres.Store)
	var members []model.Record
	for i := range model.MaxIn + 5 {
		members = append(members, model.Record{"user": "u" + strconv.Itoa(i), "org": "o"})
	}
	addAll(t, s, "member", members...)
	addAll(t, s, "doc", model.Record{"owner": "u0"}, model.Record{"owner": "u204"}, model.Record{"owner": "zz"})
	listed := &model.Expr{Op: model.ExprValues, Resource: "member", Field: "user"}
	err := s.ViewForTest(t.Context(), func(tx pgx.Tx) error {
		ms, ok, err := s.BoundedMembersForTest(t.Context(), tx, listed)
		if err == nil && (!ok || len(ms) != model.MaxIn+1) {
			err = fmt.Errorf("the probe holds %d members (computed %v), want %d", len(ms), ok, model.MaxIn+1)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	for _, c := range []struct {
		cmp  model.Cmp
		want string
	}{{model.In, "[u0 u204]"}, {model.NotIn, "[zz]"}} {
		ws, err := doc.Scope([]model.Cond{model.CondExpr("owner", nil, c.cmp, listed)})
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(owners(t, s, ws)); got != c.want {
			t.Errorf("%s a list of %d: the owners are %s, want %s", c.cmp, model.MaxIn+5, got, c.want)
		}
		if _, sql, _ := listPlan(t, s, ws); !strings.Contains(sql, "(SELECT") {
			t.Errorf("a list past MaxIn is not a subquery:\n%s", sql)
		}
	}
}

// Two lists of one resource and field that differ only by their where are two answers (G18 M2): the memo of a statement is keyed by the
// whole list, so the second list does not get the members of the first.
func TestTwoListsDifferingByTheirWhereAreNotOneMemo(t *testing.T) {
	t.Parallel()
	member, doc := memberRes()
	s := newStore(t, []model.Resource{member, doc}).(*postgres.Store)
	addAll(t, s, "member", model.Record{"user": "ua", "org": "oa"}, model.Record{"user": "ub", "org": "ob"})
	addAll(t, s, "doc", model.Record{"owner": "ua"}, model.Record{"owner": "ub"}, model.Record{"owner": "uc"})
	of := func(org string) model.Cond {
		return model.CondExpr("owner", nil, model.In, &model.Expr{Op: model.ExprValues, Resource: "member", Field: "user", Conds: []model.Cond{model.CondEq("org", org)}})
	}
	ws, err := doc.Scope([]model.Cond{model.CondAny(of("ob"), of("oa"))})
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(owners(t, s, ws)); got != "[ua ub]" {
		t.Errorf("the owners are %s, want [ua ub]", got)
	}
}
