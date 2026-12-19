// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/schema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/model"
)

// The probe of normalize needs a transaction of the database: one it cannot begin is the error, and want is left as declared.
func TestNormalizeFailsWithoutATransaction(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{{Name: "sale", Plural: "sales", Fields: []model.Field{{Name: "qty", Type: model.Int},
		{Name: "total", Type: model.Int, Optional: true, Generated: true, GeneratedAs: "-", GeneratedSQL: `"qty" * 2`}}}}
	realm, err := Realm(rs)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig("postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cfg)
	_ = db.Close()
	if err := normalize(context.Background(), db, realm.Schemas[0], declared(rs)); err == nil {
		t.Fatal("normalize over a closed database said nothing")
	}
	if own := declared(rs); !own["sales"]["c total"] || own["sales"]["k sales_total_check"] || len(own) != 1 {
		t.Errorf("declared: %v, want the generated total alone", own)
	}
}

// Review L4: the DROP COLUMNs of a table whose expression is set leave its change for one of their own, planned after the SET EXPRESSION;
// a change left with nothing goes, and another table keeps its drops.
func TestTheDropsOfATableWhoseExpressionIsSetComeLate(t *testing.T) {
	t.Parallel()
	sales, buyers, shops := &schema.Table{Name: "sales"}, &schema.Table{Name: "buyers"}, &schema.Table{Name: "shops"}
	add, drop, gone := &schema.AddColumn{C: &schema.Column{Name: "n"}}, &schema.DropColumn{C: &schema.Column{Name: "price"}}, &schema.DropColumn{C: &schema.Column{Name: "old"}}
	early, late := dropsAfter([]schema.Change{
		&schema.ModifyTable{T: sales, Changes: []schema.Change{add, drop}},
		&schema.ModifyTable{T: buyers, Changes: []schema.Change{gone}},
		&schema.ModifyTable{T: shops, Changes: []schema.Change{gone}},
		&schema.AddTable{T: &schema.Table{Name: "fresh"}},
	}, map[string]bool{"sales": true, "shops": true})
	shape := func(cs []schema.Change) (out []string) {
		for _, c := range cs {
			switch c := c.(type) {
			case *schema.ModifyTable:
				out = append(out, fmt.Sprintf("%s %d", c.T.Name, len(c.Changes)))
			case *schema.AddTable:
				out = append(out, "add "+c.T.Name)
			}
		}
		return out
	}
	if got, want := shape(early), []string{"sales 1", "buyers 1", "add fresh"}; !slices.Equal(got, want) {
		t.Errorf("early: %v, want %v", got, want)
	}
	if got, want := shape(late), []string{"sales 1", "shops 1"}; !slices.Equal(got, want) || late[0].(*schema.ModifyTable).Changes[0] != drop {
		t.Errorf("late: %v, want %v, the drop of price first", got, want)
	}
}

// failingLate is a driver whose plan of the late drops fails: the error is the plan's, never a plan without them.
type failingLate struct {
	migrate.Driver
	calls int
}

func (d *failingLate) PlanChanges(context.Context, string, []schema.Change, ...migrate.PlanOption) (*migrate.Plan, error) {
	if d.calls++; d.calls > 1 {
		return nil, errors.New("the late plan")
	}
	return &migrate.Plan{}, nil
}

func TestAFailedPlanOfTheLateDropsIsTheError(t *testing.T) {
	t.Parallel()
	sales := &schema.Table{Name: "sales"}
	d := concurrent{Driver: &failingLate{}}
	_, err := d.PlanChanges(context.Background(), "x", []schema.Change{
		setExpression{exprChange: exprChange{table: "sales", column: "total", expr: "1"}},
		&schema.ModifyTable{T: sales, Changes: []schema.Change{&schema.DropColumn{C: &schema.Column{Name: "price"}}}},
	})
	if err == nil || err.Error() != "the late plan" {
		t.Fatalf("%v, want the error of the late plan", err)
	}
}
