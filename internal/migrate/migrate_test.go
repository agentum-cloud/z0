package migrate_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// fixture has every kind of index: Filter, Sort, Unique, and a type of each family.
var fixture = []model.Resource{
	{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "number", Type: model.String, Required: true, Filter: true},
		{Name: "total", Type: model.Int, Filter: true},
		{Name: "paid", Type: model.Bool, Filter: true},
		{Name: "placed_at", Type: model.Time, Filter: true},
		{Name: "contact", Type: model.Email, Filter: true},
		{Name: "phone", Type: model.Phone},
	}},
	{Name: "product", Plural: "products", Fields: []model.Field{
		{Name: "sku", Type: model.String, Required: true, Unique: true},
		{Name: "rank", Type: model.Int, Required: true, Sort: true},
	}},
}

// A column is "name type NULL|NOT NULL"; an index is "name (cols) [unique] [live]".
func shape(s *schema.Schema, table string) (cols, idx []string, pk string) {
	t, _ := s.Table(table)
	for _, c := range t.Columns {
		typ, _ := postgres.FormatType(c.Type.Type)
		null := "NOT NULL"
		if c.Type.Null {
			null = "NULL"
		}
		cols = append(cols, c.Name+" "+typ+" "+null)
	}
	for _, i := range t.Indexes {
		var parts []string
		for _, p := range i.Parts {
			parts = append(parts, p.C.Name)
		}
		d := i.Name + " (" + strings.Join(parts, ", ") + ")"
		if i.Unique {
			d += " unique"
		}
		for _, a := range i.Attrs {
			if p, ok := a.(*postgres.IndexPredicate); ok {
				d += " WHERE " + p.P
			}
		}
		idx = append(idx, d)
	}
	for _, c := range t.PrimaryKey.Parts {
		pk += c.C.Name + " "
	}
	return cols, idx, pk
}

func TestRealmHasTheColumnsAndIndexesOfTheOldDDL(t *testing.T) {
	realm, err := migrate.Realm(fixture)
	if err != nil {
		t.Fatal(err)
	}
	cols, idx, pk := shape(realm.Schemas[0], "orders")
	wantCols := `id uuid NOT NULL|version bigint NOT NULL|created_at timestamptz NOT NULL|updated_at timestamptz NOT NULL|created_by text NULL|updated_by text NULL|deleted_at timestamptz NULL|deleted_by text NULL|number text NOT NULL|total bigint NULL|paid boolean NULL|placed_at timestamptz NULL|contact text NULL|phone text NULL`
	const live = " WHERE (deleted_at IS NULL)"
	wantIdx := "orders_created_at_id_idx (created_at, id)" + live + "|orders_updated_at_id_idx (updated_at, id)" + live +
		"|orders_number_created_at_id_idx (number, created_at, id)" + live + "|orders_total_created_at_id_idx (total, created_at, id)" + live +
		"|orders_paid_created_at_id_idx (paid, created_at, id)" + live + "|orders_placed_at_created_at_id_idx (placed_at, created_at, id)" + live +
		"|orders_contact_created_at_id_idx (contact, created_at, id)" + live
	if got := strings.Join(cols, "|"); got != wantCols {
		t.Errorf("orders columns:\n%s\nwant\n%s", got, wantCols)
	}
	if got := strings.Join(idx, "|"); got != wantIdx {
		t.Errorf("orders indexes:\n%s\nwant\n%s", got, wantIdx)
	}
	if pk != "id " {
		t.Errorf("orders primary key %q", pk)
	}
	_, idx, _ = shape(realm.Schemas[0], "products")
	if want := "products_sku_key (sku) unique" + live + "|products_created_at_id_idx (created_at, id)" + live + "|products_updated_at_id_idx (updated_at, id)" + live + "|products_rank_id_idx (rank, id)" + live; strings.Join(idx, "|") != want {
		t.Errorf("products indexes:\n%s\nwant\n%s", strings.Join(idx, "|"), want)
	}
	cols, idx, pk = shape(realm.Schemas[0], "z0_idempotency")
	if len(cols) != 8 || cols[0] != "actor text NOT NULL" || cols[6] != "body bytea NOT NULL" || pk != "actor key " || strings.Join(idx, "") != "z0_idempotency_created_at_idx (created_at)" {
		t.Errorf("keys table: %v %v %q", cols, idx, pk)
	}
}

func TestDDLRejectsWhatValidateRejects(t *testing.T) {
	if _, err := migrate.DDL([]model.Resource{{Name: "Bad"}}); err == nil {
		t.Error("an invalid resource should be refused")
	}
}

// TestTheDDLMakesTheRealm applies the DDL to a database of its own and has Atlas
// inspect it back: no difference to the Realm means the tables are the ones the
// stores need.
func TestTheDDLMakesTheRealm(t *testing.T) {
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	open := func(db string) (*sql.DB, error) {
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, err
		}
		if db != "" {
			cfg.Database = db
		}
		d := stdlib.OpenDB(*cfg)
		return d, d.PingContext(ctx)
	}
	admin, err := open("")
	if err != nil {
		t.Skipf("no PostgreSQL at %s: %v", dsn, err)
	}
	defer func() { _ = admin.Close() }()
	var b [6]byte
	rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = admin.Exec("DROP DATABASE " + name + " WITH (FORCE)") }()
	db, err := open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	ddl, err := migrate.DDL(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatalf("%v\n%s", err, ddl)
	}
	drv, err := postgres.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	got, err := drv.InspectSchema(ctx, "public", nil)
	if err != nil {
		t.Fatal(err)
	}
	realm, err := migrate.Realm(fixture)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := drv.SchemaDiff(got, realm.Schemas[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Errorf("the database differs from the Realm: %v", changes)
	}
}
