// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"

	"ariga.io/atlas/sql/migrate"
)

// What writes a control table is found by its verb, its table and its line, however it is written; what only looks like one is let through.
func TestLintRefusesAMigrationThatWritesARule(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]string{ // the findings, as line:verb table
		"INSERT INTO decisions (id) VALUES (1);":                                                          "1:INSERT decisions",
		"insert\n into\n flows values (1)":                                                                "1:INSERT flows",
		"-- one\n\nUpDaTe decision_versions SET reason = 'x';":                                            "3:UPDATE decision_versions",
		"UPDATE ONLY (flow_versions) SET a = 1; UPDATE ONLY flow_tasks SET a = 1":                         "1:UPDATE flow_versions 1:UPDATE flow_tasks",
		"DELETE FROM z0_owner;\nDELETE FROM z0_known USING x;":                                            "1:DELETE z0_owner 2:DELETE z0_known",
		"MERGE INTO decisions d USING x ON x.id = d.id WHEN MATCHED THEN UPDATE SET a = 1":                "1:MERGE decisions",
		"COPY flows (id, name) FROM '/tmp/x'; COPY public.flows FROM STDIN":                               "1:COPY flows 1:COPY flows",
		"TRUNCATE decisions; TRUNCATE TABLE ONLY orders, flows *, public.decision_versions":               "1:TRUNCATE decisions 1:TRUNCATE flows 1:TRUNCATE decision_versions",
		`INSERT INTO "decisions" VALUES (1); UPDATE "public"."flows" SET a = 1`:                           "1:INSERT decisions 1:UPDATE flows",
		"DELETE FROM public . decisions; DELETE FROM shop.public.decisions":                               "1:DELETE decisions 1:DELETE decisions",
		"DELETE/* now */FROM -- of all\n decisions":                                                       "1:DELETE decisions",
		"WITH v AS (INSERT INTO flow_versions SELECT 1 RETURNING id)\nUPDATE flows SET a = v.id":          "1:INSERT flow_versions 2:UPDATE flows",
		"CREATE TRIGGER t BEFORE INSERT OR UPDATE OF a, b ON decisions FOR EACH ROW EXECUTE FUNCTION f()": "1:CREATE TRIGGER decisions",
		"CREATE OR REPLACE TRIGGER t AFTER UPDATE ON public.flows EXECUTE FUNCTION f();":                  "1:CREATE TRIGGER flows",
		`CREATE CONSTRAINT TRIGGER "on" AFTER INSERT ON "z0_owner" EXECUTE FUNCTION f()`:                  "1:CREATE TRIGGER z0_owner",
		"CREATE TRIGGER z0_audit AFTER INSERT ON flows EXECUTE FUNCTION f(z0_audit); SELECT z0_audit()":   "1:CREATE TRIGGER flows",
		"CREATE TRIGGER t AFTER INSERT ON flows EXECUTE FUNCTION public.z0_audit_too()":                   "1:CREATE TRIGGER flows",
		"CREATE TRIGGER t AFTER INSERT ON flows EXECUTE FUNCTION crm.z0_audit()":                          "1:CREATE TRIGGER flows",
		"CREATE FUNCTION f() RETURNS void BEGIN ATOMIC DELETE FROM decisions; END":                        "1:DELETE decisions",
		"CREATE TRIGGER t AFTER INSERT ON flows":                                                          "1:CREATE TRIGGER flows",
		"SELECT 'it''s'; SELECT E'\\''; UPDATE flows SET a = 'x'":                                         "1:UPDATE flows",
		"SELECT $$ ' $$, $a$ $$ $a$, a$b FROM x;\nDELETE FROM flows":                                      "2:DELETE flows",
		"/* a /* b */ c */ DELETE FROM flows":                                                             "1:DELETE flows",

		"DROP TRIGGER IF EXISTS t ON decisions":                                "1:DROP TRIGGER decisions",
		"CREATE RULE r AS ON UPDATE TO orders DO UPDATE z0_owner SET ids=NULL": "1:UPDATE z0_owner",
		// a comment and a string that look like one
		"-- UPDATE decisions SET a = 1\nSELECT 1":                                            "",
		"/* UPDATE decisions SET a = 1; /* */ DELETE FROM flows */ SELECT 1":                 "",
		"INSERT INTO notes VALUES ('DELETE FROM decisions', E'\\'; UPDATE flows SET a = 1')": "",
		`COMMENT ON TABLE orders IS 'it''s; UPDATE flows SET a = 1'`:                         "",
		`INSERT INTO "x; UPDATE flows SET a" VALUES (1)`:                                     "",
		// tables and columns of the application
		"INSERT INTO decisions_log SELECT * FROM decisions; UPDATE my_flows SET a = 1":          "",
		"UPDATE orders SET decisions = 1, flows = 2; INSERT INTO orders (decisions) VALUES (1)": "",
		"UPDATE crm.decisions SET a = 1; INSERT INTO crm.flows VALUES (1)":                      "",
		`UPDATE "Decisions" SET a = 1`: "",
		"INSERT INTO orders SELECT 1 FROM flows WHERE id IN (SELECT id FROM decisions)":         "",
		"CREATE TRIGGER t AFTER INSERT ON orders WHEN (NEW.a = 1) EXECUTE FUNCTION decisions()": "",
		"CREATE TRIGGER t AFTER INSERT; UPDATE orders SET a = 1":                                "",
		// what reads one, or changes no row of it
		"CREATE TRIGGER flows_audit AFTER INSERT OR DELETE OR UPDATE ON public.flows FOR EACH ROW EXECUTE FUNCTION public.z0_audit('flow', '[]');":        "", // as pg_dump writes it
		`CREATE TRIGGER a AFTER INSERT ON flows EXECUTE PROCEDURE "public"."z0_audit"()`:                                                                  "",
		`CREATE OR REPLACE TRIGGER "flows_audit" AFTER INSERT OR UPDATE OR DELETE ON "flows" FOR EACH ROW EXECUTE FUNCTION z0_audit('flow', '["name"]');`: "",
		"COPY flows TO '/tmp/x'; COPY flows (id) TO '/tmp/x'; COPY (SELECT 1 FROM flows) TO '/tmp/x'":                                                     "",
		"SELECT * FROM decisions FOR UPDATE; SELECT 1 FROM flows f FOR NO KEY UPDATE OF f":                                                                "",
		"ALTER TABLE decisions ADD COLUMN a text; CREATE INDEX i ON flows (a); LOCK TABLE flows":                                                          "",
		"GRANT SELECT, INSERT, UPDATE, DELETE, TRUNCATE ON decisions TO app; GRANT UPDATE (flows) ON orders TO app":                                       "",
		"INSERT INTO orders VALUES (1) ON CONFLICT (id) DO UPDATE SET a = 1":                                                                              "",
		// the two that the pages name: nobody reads them here
		"DO $$ BEGIN DELETE FROM decisions; END $$":                                                     "",
		"CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql AS $f$ BEGIN DELETE FROM decisions; END $f$": "",
		// what does not end
		"SELECT 'x": "", "SELECT $a$ x": "", "/* x": "", `SELECT "x`: "", "INSERT INTO": "", "TRIGGER": "", "TRUNCATE": "", "CREATE TRIGGER": "", "COPY flows (": "", "E'\\": "", "": "",
	} {
		var got []string
		for _, w := range controlWrites(sql) {
			got = append(got, fmt.Sprintf("%d:%s %s", w.line, w.verb, w.table))
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%s\nis %q, want %q", sql, s, want)
		}
	}
	// the refusal names what no owner can do, by the sections of the page that do it
	s := controlWrites("UPDATE decisions SET deleted_at = now()")[0].String()
	page, err := os.ReadFile("../../docs/operating.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"A resource that is renamed", "Taking away a resource, or a value of a status"} {
		if !strings.Contains(s, `"`+section+`"`) || !strings.Contains(string(page), "# "+section+"\n") {
			t.Errorf("the refusal or the page lacks %q: %s", section, s)
		}
	}
}

// What z0 itself writes passes: the migrations of the examples, and the SQL of its modules. (The migrations that `z0 init` writes, the trail among them, go
// through `migrate lint` and `migrate check` in TestTheMigrationOfInitIsTheGenerators of cmd/z0.)
func TestTheMigrationsOfZ0PassTheLint(t *testing.T) {
	t.Parallel()
	var files []string
	for pattern, least := range map[string]int{"../../examples/*/z0/migrations/*.sql": 21, "../../examples/*/z0/*/*/*.sql": 2, "../../examples/*/stored/*.sql": 2, "../../contrib/*/*.sql": 1} {
		found, err := filepath.Glob(pattern)
		if err != nil || len(found) < least {
			t.Fatalf("%s: %d files, want %d at least: %v", pattern, len(found), least, err)
		}
		files = append(files, found...)
	}
	ddl, err := os.ReadFile("../../contrib/identity/testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Modules: map[string][]model.Column{}}
	identity, err := os.ReadFile("../../contrib/identity/identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SQL = []Raw{{Name: "identity", Text: string(identity)}}
	module, _, _ := strings.Cut(string(ddl), "CREATE TABLE \"decisions\"")
	for _, table := range strings.Split(module, "CREATE TABLE \"")[1:] {
		name, body, _ := strings.Cut(table, "\" (")
		body, _, _ = strings.Cut(body, "\n)")
		for _, line := range strings.Split(body, "\n  \"")[1:] {
			col, _, _ := strings.Cut(line, "\"")
			cfg.Modules[name] = append(cfg.Modules[name], model.Column{Name: col})
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dataWrites([]migrate.File{migrate.NewLocalFile(f, b)}, cfg) {
			if d.Code == PrivateWrite {
				t.Errorf("%s:%d: %s", f, d.Line, d.Text)
			}
		}
		if ws := controlWrites(string(b)); len(ws) > 0 {
			t.Errorf("%s:%d: %s", f, ws[0].line, ws[0])
		}
	}
}

func TestLintDataMatrix(t *testing.T) {
	t.Parallel()
	for _, stmt := range []string{"CREATE RULE r AS ON UPDATE TO shop DO UPDATE z0_owner SET n=2", "DROP TRIGGER trail ON z0_owner"} {
		if ws := controlWrites(stmt); len(ws) != 1 || ws[0].table != "z0_owner" {
			t.Error(stmt, ws)
		}
	}
	identity, err := os.ReadFile("../../contrib/identity/identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Modules: map[string][]model.Column{}, SQL: []Raw{{Name: "identity", Text: string(identity)}}}
	for _, table := range []string{"invoices", `"public"."users"`, "settings", "z0_files", "z0_file_chunks", "token", "password", "api_keys", "passkey_credential", "oauth_clients"} {
		if table != "invoices" {
			cfg.Modules[strings.Trim(strings.TrimPrefix(table, `"public".`), "\"")] = []model.Column{{Name: "n"}}
		}

		for _, stmt := range []string{"DROP TRIGGER IF EXISTS trail ON %s", "CREATE RULE r AS ON UPDATE TO shop DO UPDATE %s SET n=2", "INSERT INTO %s DEFAULT VALUES", "UPDATE ONLY %s SET n=2", "DELETE FROM %s", "MERGE INTO %s USING changes ON true WHEN MATCHED THEN DELETE", "COPY %s (a) FROM STDIN", "TRUNCATE TABLE %s", "ALTER TABLE IF EXISTS ONLY %s DISABLE TRIGGER ALL"} {
			verb := strings.Fields(stmt)[0]
			if verb == "CREATE" {
				verb = "UPDATE"
			}
			if verb == "ALTER" {
				verb = "DISABLE TRIGGER"
			}
			sql := "-- comment\n" + fmt.Sprintf(stmt, table)
			ds := dataWrites([]migrate.File{migrate.NewLocalFile("001.sql", []byte(sql))}, cfg)
			if len(ds) != 1 || ds[0].Line != 2 || !strings.Contains(ds[0].Text, verb) || (ds[0].Code == DataNote) != (table == "invoices") {
				t.Error(sql, ds)
			}
		}
	}
	for sql, want := range map[string]string{
		"UPDATE identity.client_marks SET consents_after=now()":         PrivateWrite,
		"UPDATE identity.client_marks SET n=2":                          DataNote,
		"UPDATE users SET department=a IS DISTINCT FROM b, n=3":         PrivateWrite,
		"UPDATE users SET department=concat(a,b)":                       DataNote,
		"UPDATE users SET department=concat(a,b), n=3":                  PrivateWrite,
		"UPDATE ONLY (public.users) AS u SET (department, \"n\")=(1,2)": PrivateWrite,
		"UPDATE sessions SET n=3":                                       DataNote,
		"CREATE TRIGGER x AFTER UPDATE ON users EXECUTE FUNCTION f()":   DataNote,
		"SET LOCAL session_replication_role = replica":                  DataNote,
	} {
		ds := dataWrites([]migrate.File{migrate.NewLocalFile("001.sql", []byte(sql))}, cfg)
		if len(ds) != 1 || ds[0].Code != want {
			t.Error(sql, ds)
		}
	}
	for sql, n := range map[string]int{
		"CREATE TABLE t(update text, truncate text); CREATE RULE r AS ON UPDATE TO orders DO NOTHING": 0,
		"INSERT INTO invoices VALUES(1) ON CONFLICT DO UPDATE SET n=2":                                1,
		"UPDATE orders SET session_replication_role=1":                                                1,
		"DROP TRIGGER IF EXISTS token_session_settle ON public.token;":                                1,
		string(identity):                         0,
		"SET session_replication_role = replica": 1,
		"CREATE TRIGGER users_audit AFTER UPDATE ON users EXECUTE FUNCTION z0_audit()":                                       0,
		"WITH a AS (DELETE FROM orders RETURNING *) INSERT INTO items SELECT * FROM a ON CONFLICT DO UPDATE SET n=3":         2,
		"TRUNCATE orders, ONLY items; ALTER TABLE orders DISABLE TRIGGER a, DISABLE TRIGGER b":                               4,
		"SELECT 1 FOR UPDATE; CREATE TRIGGER tr AFTER UPDATE OF n ON t EXECUTE FUNCTION x(); -- DELETE FROM users":           0,
		"DO $$ BEGIN UPDATE users SET id=1; END $$; CREATE FUNCTION f() RETURNS void LANGUAGE sql AS 'DELETE FROM settings'": 0,
	} {
		if ds := dataWrites([]migrate.File{migrate.NewLocalFile("001.sql", []byte(sql))}, cfg); len(ds) != n {
			t.Error(sql, ds)
		}
	}
}
