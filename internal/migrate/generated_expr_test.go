// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// exprSales is a Sale whose total is a GeneratedAs field and whose qty has a Check, with the SQL the root compiles (written here as z0 writes
// it, not as PostgreSQL prints it: the quoted literal, the cast, the bare column); total is the expression of total.
func exprSales(total string, check ...string) []model.Resource {
	qty := `"qty" > 0`
	if len(check) > 0 {
		qty = check[0]
	}
	return []model.Resource{{Name: "sale", Plural: "sales", Fields: []model.Field{
		{Name: "qty", Type: model.Int, CheckExpr: "-", CheckSQL: qty},
		{Name: "total", Type: model.Int, Optional: true, Generated: true, GeneratedAs: "-", GeneratedSQL: total}}}}
}

const totalTimes10 = `("qty"::numeric * '10'::numeric)`

// fileOf is the text of the file f of the directory of cfg.
func fileOf(t *testing.T, cfg migrate.Config, f string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(cfg.Dir, f))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// T8: the diff writes the generated column (STORED) and the CHECK; a second diff and Check find nothing, because both compare PostgreSQL's
// print of the declared text (normalize); the start's drift check of a database the DDL made is clean; a changed expression is a SET
// EXPRESSION in the next file and a difference of the drift check.
func TestAGeneratedExpressionAndACheckMigrateOnceAndDriftClean(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	ctx := context.Background()
	f, err := migrate.Diff(ctx, cfg, exprSales(totalTimes10), "a_sales")
	if err != nil {
		t.Fatal(err)
	}
	if text := fileOf(t, cfg, f); !strings.Contains(text, "GENERATED ALWAYS AS") || !strings.Contains(text, "STORED") || !strings.Contains(text, `CONSTRAINT "sales_qty_check" CHECK`) {
		t.Fatalf("the first file: %s", text)
	}
	if again, err := migrate.Diff(ctx, cfg, exprSales(totalTimes10), "again"); err != nil || again != "" {
		t.Fatalf("a second diff wrote %q (%v), want nothing", again, err)
	}
	if err := migrate.Check(ctx, cfg, exprSales(totalTimes10)); err != nil {
		t.Fatalf("Check: %v", err)
	}
	ddl, err := migrate.DDL(exprSales(totalTimes10))
	if err != nil {
		t.Fatal(err)
	}
	live, _ := scratch(t)
	if _, err := live.ExecContext(ctx, ddl); err != nil {
		t.Fatal(err)
	}
	if drift, err := migrate.Drift(ctx, live, exprSales(totalTimes10)); err != nil || len(drift) != 0 {
		t.Fatalf("drift of the declared database: %v %v", drift, err)
	}
	// a changed expression: the next file sets it, the drift check of the old database says it
	twenty := `("qty"::numeric * '20'::numeric)`
	set, err := migrate.Diff(ctx, cfg, exprSales(twenty), "twenty")
	if err != nil {
		t.Fatal(err)
	}
	if text := fileOf(t, cfg, set); !strings.Contains(text, `ALTER TABLE "sales" ALTER COLUMN "total" SET EXPRESSION AS (`) || !strings.Contains(text, "'20'::numeric") {
		t.Fatalf("the file of a changed expression: %s", text)
	}
	if again, err := migrate.Diff(ctx, cfg, exprSales(twenty), "again"); err != nil || again != "" {
		t.Fatalf("after the SET EXPRESSION a diff wrote %q (%v), want nothing", again, err)
	}
	drift, err := migrate.Drift(ctx, live, exprSales(twenty))
	if err != nil || len(drift) != 1 || drift[0].Kind != migrate.GeneratedDiffers || drift[0].Name != "total" || drift[0].Kind.Blocking() {
		t.Fatalf("drift of the old expression: %v %v, want one GeneratedDiffers of total that warns", drift, err)
	}
	// a changed Check: Atlas matches a check by its name, z0 compares the prints; the next file drops and adds it, the drift check says it
	one := `"qty" > 1`
	moved, err := migrate.Diff(ctx, cfg, exprSales(twenty, one), "check")
	if err != nil {
		t.Fatal(err)
	}
	if text := fileOf(t, cfg, moved); !strings.Contains(text, `DROP CONSTRAINT "sales_qty_check", ADD CONSTRAINT "sales_qty_check" CHECK (`) || !strings.Contains(text, "> 1") {
		t.Fatalf("the file of a changed Check: %s", text)
	}
	if again, err := migrate.Diff(ctx, cfg, exprSales(twenty, one), "again"); err != nil || again != "" {
		t.Fatalf("after the changed Check a diff wrote %q (%v), want nothing", again, err)
	}
	drift, err = migrate.Drift(ctx, live, exprSales(totalTimes10, one))
	if err != nil || len(drift) != 1 || drift[0].Kind != migrate.CheckMissing || drift[0].Name != "sales_qty_check" {
		t.Fatalf("drift of the old Check: %v %v, want the check that differs", drift, err)
	}
}

// T10: a column that exists plain cannot become a generated one: the diff is refused with what to do, and the drift check says it.
func TestAPlainColumnCannotBecomeGenerated(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	ctx := context.Background()
	plain := exprSales("")
	if _, err := migrate.Diff(ctx, cfg, plain, "a_sales"); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Diff(ctx, cfg, exprSales(totalTimes10), "generated"); err == nil || !strings.Contains(err.Error(), "declare a new field") {
		t.Fatalf("plain to generated: %v, want a refusal that says to declare a new field", err)
	}
	ddl, err := migrate.DDL(plain)
	if err != nil {
		t.Fatal(err)
	}
	live, _ := scratch(t)
	if _, err := live.ExecContext(ctx, ddl); err != nil {
		t.Fatal(err)
	}
	drift, err := migrate.Drift(ctx, live, exprSales(totalTimes10))
	if err != nil || !slices.ContainsFunc(drift, func(d migrate.Difference) bool {
		return d.Kind == migrate.GeneratedDiffers && strings.Contains(d.Text, "is not generated")
	}) {
		t.Fatalf("drift of a plain column declared generated: %v %v", drift, err)
	}
}

// An expression PostgreSQL refuses (now() is not IMMUTABLE) fails the diff, which probes it, naming the table: never a file that does not run.
func TestAnExpressionPostgreSQLRefusesFailsTheDiff(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	_, err := migrate.Diff(context.Background(), cfg, exprSales(`extract(epoch from now())::bigint`), "a_sales")
	if err == nil || !strings.Contains(err.Error(), "sales") {
		t.Fatalf("a volatile expression: %v, want a refusal naming the table", err)
	}
	// the start's drift check probes it the same way: it cannot check the database, and says why
	live, _ := scratch(t)
	if _, err := migrate.Drift(context.Background(), live, exprSales(`extract(epoch from now())::bigint`)); err == nil || !strings.Contains(err.Error(), "PostgreSQL refuses") {
		t.Fatalf("the drift check of a volatile expression: %v, want the probe's refusal", err)
	}
}
