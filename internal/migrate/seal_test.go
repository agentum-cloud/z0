// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

const vaultID = "6f1c2b0e-8d2a-4c41-9b7e-1f0a2d3c4b5a"

// vaults is a resource with a Secret of several kinds, one of them named by a word of SQL, and a Private one beside it.
func vaults() []model.Resource {
	return model.Link([]model.Resource{
		{Name: "vault", Plural: "vaults", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20}, {Name: "user", Type: model.String, Secret: true, Optional: true},
			{Name: "amount", Type: model.Decimal, Precision: 10, Scale: 2, Secret: true, Optional: true}, {Name: strings.Repeat("w", 40), Type: model.JSON, Secret: true, Optional: true}}},
		{Name: "strongbox", Plural: "strongboxes", Private: true, Fields: []model.Field{{Name: "code", Type: model.String, MaxLength: 20, Secret: true}}},
	})
}

func sealOf(t *testing.T, v any) string {
	t.Helper()
	k, err := model.NewKeys([]byte(strings.Repeat("k", model.KEKLen)))
	if err != nil {
		t.Fatal(err)
	}
	s, err := k.SealValue("vault", "user", vaultID, v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// refusal is what PostgreSQL says of the refusal err of a CHECK.
func refusal(t *testing.T, err error) pgconn.PgError {
	t.Helper()
	pe, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pe.Code != "23514" {
		t.Fatalf("%v is no refusal of a CHECK", err)
	}
	return *pe
}

// A database that an older release made, whose values are sealed, gets the check of each sealed column in one file, once, and no value is touched. Until then
// its start is refused, and so it is while a check was never validated. A program that knows nothing of a check starts, and is told of it. A Secret that is
// dropped takes its check with it.
func TestAnOlderDatabaseGetsTheChecksOfItsSeals(t *testing.T) {
	t.Parallel()
	ctx, rs := context.Background(), vaults()
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	old, checks := ddl, []string{}
	for _, r := range rs {
		for _, f := range r.SealedFields() {
			name := r.SealedCheck(f.Name).Name
			old, checks = old+fmt.Sprintf("ALTER TABLE %q DROP CONSTRAINT %q;\n", r.Plural, name), append(checks, name)
		}
	}
	if len(checks) != 4 {
		t.Fatalf("the checks: %q", checks)
	}
	db, u := scratch(t)
	_, dev := scratch(t)
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%.90s: %v", q, err)
		}
	}
	run(old)
	run(`INSERT INTO vaults (id, version, created_at, updated_at, name, "user", amount) VALUES ($1, 1, now(), now(), 'a', $2, $3)`, vaultID, sealOf(t, "bob"), sealOf(t, json.Number("12.50")))
	run(`INSERT INTO vaults (id, version, created_at, updated_at, name) VALUES (gen_random_uuid(), 1, now(), now(), 'bare')`)
	run(`INSERT INTO strongboxes (code) VALUES ($1)`, sealOf(t, ""))
	rows := func() (s string) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT (SELECT string_agg(xmin::text || v::text, ',' ORDER BY id) FROM vaults v) || (SELECT string_agg(xmin::text || s::text, ',') FROM strongboxes s)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	misses := func(rs []model.Resource) (names []string) {
		t.Helper()
		ds, err := migrate.Drift(ctx, readOnly(t, u), rs)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			if d.Kind != migrate.SealUnchecked || !d.Kind.Blocking() || d.Kind.Unwaivable() || !strings.HasSuffix(d.Text, "may hold values that are not sealed") {
				t.Errorf("%+v", d)
			}
			names = append(names, d.Name)
		}
		return names
	}
	same := func(got, want []string) bool {
		return slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want)))
	}
	if got := misses(rs); !same(got, checks) {
		t.Errorf("the start misses %q, want %q", got, checks)
	}

	cfg := migrate.Config{Dir: t.TempDir(), DevURL: dev}
	addFile(t, cfg.Dir, "20260101000000_old.sql", old)
	f, err := migrate.Diff(ctx, cfg, rs, "seals")
	if err != nil {
		t.Fatal(err)
	}
	text := fileOf(t, cfg, f)
	if strings.Count(text, "ADD CONSTRAINT") != 4 || strings.Contains(text, "DROP") || strings.Contains(text, "txmode") {
		t.Errorf("the migration:\n%s", text)
	}
	for _, name := range []string{"again", "and_again"} {
		if f, err := migrate.Diff(ctx, cfg, rs, name); f != "" || err != nil {
			t.Errorf("a diff after it: %q %v", f, err)
		}
	}
	if ds, err := migrate.Lint(ctx, cfg, 1); err != nil || len(ds) != 0 {
		t.Errorf("lint: %v %v", ds, err)
	}
	was := rows()
	run(text)
	if now := rows(); now != was {
		t.Errorf("a value was touched:\n%s\nwas\n%s", now, was)
	}
	if got := misses(rs); got != nil {
		t.Errorf("after the migration the start misses %q", got)
	}
	_, err = db.ExecContext(ctx, `UPDATE vaults SET "user" = 'PLAIN-0461' WHERE id = $1`, vaultID)
	if name := refusal(t, err).ConstraintName; name != "vaults_user_sealed" {
		t.Errorf("a plain text is refused by %q", name)
	}

	// a check that holds the new rows alone
	add := regexp.MustCompile(`ADD CONSTRAINT "vaults_user_sealed" CHECK .*?::text\)`).FindString(text)
	run(`ALTER TABLE vaults DROP CONSTRAINT vaults_user_sealed`)
	run(`ALTER TABLE vaults ` + add + ` NOT VALID`)
	if got := misses(rs); !slices.Equal(got, []string{"vaults_user_sealed"}) {
		t.Errorf("a check that was never validated: the start misses %q", got)
	}
	run(`ALTER TABLE vaults VALIDATE CONSTRAINT vaults_user_sealed`)
	if got := misses(rs); got != nil {
		t.Errorf("validated, the start misses %q", got)
	}

	// a large table: the check for the new rows alone in the file of the diff, and the look at the old ones in the next
	split := migrate.Config{Dir: t.TempDir(), DevURL: dev}
	addFile(t, split.Dir, "20260101000000_old.sql", old)
	addFile(t, split.Dir, "20260102000000_seals.sql", strings.ReplaceAll(text, "::text);", "::text) NOT VALID;"))
	addFile(t, split.Dir, "20260103000000_look.sql", `ALTER TABLE vaults VALIDATE CONSTRAINT vaults_user_sealed;`)
	if err := migrate.Check(ctx, split, rs); err != nil {
		t.Errorf("the two files of a large table: %v", err)
	}

	// a program for which the field is no Secret
	plain := vaults()
	plain[0].Fields[1].Secret = false
	ds, err := migrate.Drift(ctx, readOnly(t, u), plain)
	if err != nil || len(ds) != 1 || ds[0].Kind != migrate.CheckExtra || ds[0].Kind.Blocking() || !strings.Contains(ds[0].Text, `"vaults_user_sealed" of table "vaults" is not declared`) {
		t.Errorf("a program that does not know the check: %+v %v", ds, err)
	}

	// the field is dropped
	less := vaults()
	less[0].Fields = less[0].Fields[:1]
	if f, err = migrate.Diff(ctx, cfg, less, "less"); err != nil {
		t.Fatal(err)
	}
	run(fileOf(t, cfg, f))
	if got := misses(less); got != nil {
		t.Errorf("with fewer Secrets the start misses %q", got)
	}
}

// A field of another type becomes a Secret, and is one no more: over values the migration is refused by the check of the seals and leaves the column as it was;
// where none has a value it is applied.
func TestAFieldOfEachTypeBecomesASecretWithNoValues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		field model.Field
		value string
	}{
		{model.Field{Name: "v", Type: model.Int, Optional: true}, "461"},
		{model.Field{Name: "v", Type: model.Decimal, Precision: 10, Scale: 2, Optional: true, CheckExpr: "-", CheckSQL: `"v" > 0`}, "461.25"},
		{model.Field{Name: "v", Type: model.Bool, Optional: true}, "true"},
		{model.Field{Name: "v", Type: model.Time, Optional: true}, "2026-12-28T04:06:01Z"},
		{model.Field{Name: "v", Type: model.JSON, Optional: true}, `{"k":"PLAIN-0461"}`},
		{model.Field{Name: "v", Type: model.String, MaxLength: 40, Optional: true, Filter: true}, "PLAIN-0461"},
	} {
		t.Run(string(model.Types[c.field.Type].Name), func(t *testing.T) {
			t.Parallel()
			of := func(f model.Field) []model.Resource {
				return []model.Resource{{Name: "till", Plural: "tills", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20}, f}}}
			}
			secret := c.field
			secret.Secret, secret.Filter, secret.CheckExpr, secret.CheckSQL = true, false, "", ""
			db, _ := scratch(t)
			_, dev := scratch(t)
			cfg := migrate.Config{Dir: t.TempDir(), DevURL: dev}
			var texts []string
			for i, rs := range [][]model.Resource{of(c.field), of(secret)} {
				f, err := migrate.Diff(ctx, cfg, rs, string(rune('a'+i)))
				if err != nil {
					t.Fatal(err)
				}
				texts = append(texts, fileOf(t, cfg, f))
			}
			if _, err := db.ExecContext(ctx, texts[0]); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO tills (id, version, created_at, updated_at, name, v) VALUES ($1, 1, now(), now(), 'a', $2)`, vaultID, c.value); err != nil {
				t.Fatal(err)
			}
			column := func() (typ, v string) {
				t.Helper()
				if err := db.QueryRowContext(ctx, `SELECT pg_typeof(v)::text, coalesce(v::text, '') FROM tills`).Scan(&typ, &v); err != nil {
					t.Fatal(err)
				}
				return typ, v
			}
			typ, v := column()
			_, err := db.ExecContext(ctx, texts[1])
			if pe := refusal(t, err); pe.ConstraintName != "tills_v_sealed" || strings.Contains(fmt.Sprintf("%+v", pe), "461") {
				t.Errorf("over a value the refusal is %+v", pe)
			}
			if nt, nv := column(); nt != typ || nv != v {
				t.Errorf("the refused migration left %s %q, was %s %q", nt, nv, typ, v)
			}
			if _, err := db.ExecContext(ctx, "UPDATE tills SET v = NULL;\n"+texts[1]); err != nil { // in one transaction
				t.Errorf("with no value:\n%s\n%v", texts[1], err)
			}
			if typ, _ := column(); typ != "text" {
				t.Errorf("the column is %s", typ)
			}
		})
	}
}

// PostgreSQL finds the seals and nothing else by the check, in a database of any collation: the ranges are read in the order of "C", in which no letter of a
// language stands between a and z.
func TestTheShapeOfASealIsTheSameInEveryDatabase(t *testing.T) {
	t.Parallel()
	seal := sealOf(t, "bob")
	good := []string{seal, sealOf(t, ""), sealOf(t, true), sealOf(t, strings.Repeat("x", 300_000)), "AZ" + strings.Repeat("azAZ09+/", 5) + "xy", "Aa" + strings.Repeat("z", 38), "Af" + strings.Repeat("Q", 38)}
	bad := []string{"", "x", "sealed", "461.25", "true", `{"k":1}`, "a" + seal[1:], "AP" + seal[2:], "Ag" + seal[2:], "Aé" + seal[2:], "AẢ" + seal[2:], "A[" + seal[2:], "A`" + seal[2:], seal[:30], seal + "\n", seal + "=",
		seal[:len(seal)-4] + "đđđđ", seal[:len(seal)-4] + "ǅƷſK", seal[:len(seal)-4] + "a-_b", seal[:len(seal)-4] + "ABCDE", " " + seal}
	check := vaults()[0].SealedCheck("user").Expr
	for name, options := range map[string]string{
		"the default":  "",
		"C":            "TEMPLATE template0 LC_COLLATE 'C' LC_CTYPE 'C'",
		"ICU, Danish":  "TEMPLATE template0 LOCALE_PROVIDER icu ICU_LOCALE 'da'",
		"ICU, Estonia": "TEMPLATE template0 LOCALE_PROVIDER icu ICU_LOCALE 'et' ICU_RULES '&a < Z'", // (z stands between s and t there)
		"builtin":      "TEMPLATE template0 LOCALE_PROVIDER builtin BUILTIN_LOCALE 'C.UTF-8'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			conn, err := pgx.Connect(t.Context(), pgtest.Scratch(t, options))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close(context.Background()) }()
			for want, texts := range map[bool][]string{true: good, false: bad} {
				for _, s := range texts {
					var is bool
					if err := conn.QueryRow(t.Context(), `SELECT `+check+` FROM (SELECT $1::text) AS s("user")`, s).Scan(&is); err != nil || is != want {
						t.Errorf("%.60q is a seal: %v, want %v (%v)", s, is, want, err)
					}
				}
			}
		})
	}
}
