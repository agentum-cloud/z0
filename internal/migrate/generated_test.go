// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

const numberingTrigger = `CREATE SEQUENCE sales_number;
CREATE FUNCTION sales_number() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  NEW.number := 'SO-' || lpad(nextval('sales_number')::text, 5, '0'); NEW.total := NEW.qty * 2; RETURN NEW; END $$;
CREATE TRIGGER sales_number BEFORE INSERT OR UPDATE ON sales FOR EACH ROW EXECUTE FUNCTION sales_number();
`

// handWritten migrates a Sale with two Generated fields, adds hand to it as a file after the migration of the resource, and returns
// what Check says and the SQL a second Diff would write ("" when it writes none).
func handWritten(t *testing.T, hand string) (check error, diff string) {
	t.Helper()
	rs := []model.Resource{{Name: "sale", Plural: "sales", Fields: []model.Field{
		{Name: "qty", Type: model.Int}, {Name: "number", Type: model.String, Optional: true, Generated: true},
		{Name: "total", Type: model.Int, Optional: true, Generated: true}}}}
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, rs, "a_sales"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "20990101000000_hand.sql"), []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Hash(cfg.Dir); err != nil {
		t.Fatal(err)
	}
	check = migrate.Check(ctx, cfg, rs)
	f, err := migrate.Diff(ctx, cfg, rs, "second")
	if err != nil {
		t.Fatal(err)
	}
	if f != "" {
		b, _ := os.ReadFile(filepath.Join(cfg.Dir, f))
		diff = string(b)
	}
	return check, diff
}

// The trigger that numbers a Generated field leaves Check and Diff clean: a Generated field is a plain nullable column of the migration.
func TestAHandWrittenTriggerOnAGeneratedFieldSurvivesTheMigrations(t *testing.T) {
	if check, diff := handWritten(t, numberingTrigger); check != nil || diff != "" {
		t.Errorf("Check: %v; Diff wrote %q", check, diff)
	}
}

// A PostgreSQL generated column that replaces the column of a Generated field is not: z0 declares a plain column, so Diff writes
// DROP EXPRESSION, which a service would apply. docs/schema.md says to use a trigger; this test holds the sentence true.
func TestAHandWrittenGeneratedColumnIsDroppedByDiff(t *testing.T) {
	check, diff := handWritten(t, `ALTER TABLE sales DROP COLUMN total;
ALTER TABLE sales ADD COLUMN total bigint GENERATED ALWAYS AS (qty * 2) STORED;`)
	if check == nil || !strings.Contains(diff, "DROP EXPRESSION") {
		t.Errorf("Check: %v; Diff wrote %q, want a DROP EXPRESSION", check, diff)
	}
}
