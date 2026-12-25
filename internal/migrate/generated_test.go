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

var saleResources = []model.Resource{{Name: "sale", Plural: "sales", Fields: []model.Field{
	{Name: "qty", Type: model.Int}, {Name: "number", Type: model.String, Optional: true, Generated: true},
	{Name: "total", Type: model.Int, Optional: true, Generated: true}}}}

// handWritten migrates a Sale with two Generated fields, adds hand to it as a file after the migration of the resource, and returns
// the SQL a second Diff would write, what Lint and Drift say of the database the files make, and what Check says.
func handWritten(t *testing.T, hand string) (diff string, lint []migrate.Diagnostic, drift []migrate.Difference, check error) {
	t.Helper()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, saleResources, "a_sales"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "20990101000000_hand.sql"), []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Hash(cfg.Dir); err != nil {
		t.Fatal(err)
	}
	check = migrate.Check(ctx, cfg, saleResources)
	f, err := migrate.Diff(ctx, cfg, saleResources, "second")
	if err != nil {
		t.Fatal(err)
	}
	if f != "" {
		b, _ := os.ReadFile(filepath.Join(cfg.Dir, f))
		diff = string(b)
	}
	if lint, err = migrate.Lint(ctx, cfg, 0); err != nil {
		t.Fatal(err)
	}
	// Drift reads the database the migrations made: replay the files on a second scratch database
	ddl, err := migrate.DDL(saleResources)
	if err != nil {
		t.Fatal(err)
	}
	live, _ := scratch(t)
	if _, err := live.ExecContext(ctx, ddl+"\n"+hand); err != nil {
		t.Fatal(err)
	}
	if drift, err = migrate.Drift(ctx, live, saleResources); err != nil {
		t.Fatal(err)
	}
	return diff, lint, drift, check
}

// What the author gives a Generated field in a hand-written file survives the migrations: a trigger that numbers it, a column default,
// and a PostgreSQL generated column (the one an audit or a total uses) that replaces the column z0 declares. Check, a second Diff and
// the start check (Drift) find nothing to change (so no DROP DEFAULT and no DROP EXPRESSION is ever written), and Lint only the DROP COLUMN of the author's own file.
func TestWhatTheAuthorGivesAGeneratedColumnSurvivesTheMigrations(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		hand  string
		lints int // Lint flags the DROP COLUMN of the generated column's own file, which is the author's
	}{
		"a trigger": {numberingTrigger, 0},
		"a default": {`ALTER TABLE sales ALTER COLUMN number SET DEFAULT 'N-0';`, 0},
		"a generated column": {`ALTER TABLE sales DROP COLUMN total;
ALTER TABLE sales ADD COLUMN total bigint GENERATED ALWAYS AS (qty * 2) STORED;`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			diff, lint, drift, check := handWritten(t, c.hand)
			if check != nil || diff != "" || len(lint) != c.lints || len(drift) != 0 {
				t.Errorf("Check: %v; Diff wrote %q; Lint %v; Drift %v", check, diff, lint, drift)
			}
		})
	}
}

// The column of a field that is not Generated is still held to its declaration: a default the author adds to it is a change.
func TestADefaultOnAFieldThatIsNotGeneratedIsStillADifference(t *testing.T) {
	t.Parallel()
	diff, _, drift, check := handWritten(t, `ALTER TABLE sales ALTER COLUMN qty SET DEFAULT 5;`)
	if check == nil || !strings.Contains(diff, "DROP DEFAULT") || len(drift) == 0 {
		t.Errorf("Check: %v; Diff wrote %q; Drift %v, want a difference", check, diff, drift)
	}
}
