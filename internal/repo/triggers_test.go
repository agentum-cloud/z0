// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// A trigger on the table of a declared resource writes or refuses rows outside the engine (outside its Hook, judge and outbox row), and the
// analyzer wrote (internal/z0vet/wrote) reads Go only: it cannot see a trigger of a migration. This test fences them: every trigger that the
// migrations of every module leave on a table of that analyzer's list is named here with the phase that drops or reshapes it, a trigger
// that is not named fails (a new one must be named here with its reason), and a name that matches no trigger fails too, so the list only shrinks.
//
// A phase names the part of the identity module that moves its writes through the engine and so drops or reshapes the trigger: the key mint,
// grants, clients, keys, signing keys, users, the CLI; "stays" is for a guard or a revoke that the database keeps for good.
var fencedTriggers = map[string]struct{ Phase, Why string }{
	"oauth_clients_deleted":    {"stays", "a soft delete of a client revokes its tokens in SQL (migration 20261221000000: the grants end in the OAuthClient delete Hook, one engine delete each); a token is a private table of identity, not a resource"},
	"oauth_clients_removed":    {"stays", "the hard delete of a client revokes its tokens the same way; the grants it leaves are no live consent of a client that is gone (the consent page and the token endpoint read the client)"},
	"users_marks":              {"stays", "the floor of a revocation mark (the later of its old value, the instant written and the last row issued for the user + 1 microsecond) and the clear of mfa_confirmed_at at a factor reset, in the transaction that writes the mark: the cut must be above every row a lagging replica made, and no reader may see a factor a reset ended (docs/identity.md, The four actions on a user)"},
	"users_cut_tokens":         {"stays", "a mark that cuts the logins of a user (sessions_valid_after or factors_reset_at rising) revokes the tokens it cuts in the transaction of the mark, so the mirror of the session record ends it there too: the tokens are a private table of identity, not a resource (migration 20261231000002)"},
	"users_mfa_fields":         {"stays", "keeps recovery_left, mfa_pending_until and mfa_locked_until of the user when factors_reset_at moves (the other triggers of the three fields are on the private tables of identity): a Generated field is a column the database fills, with no version or updated_at change (migrations 20261231000005 and 20261231000006)"},
	"oauth_grants_revoked":     {"stays", "revokes the tokens of a grant in the engine's transaction: they are a private table of identity, not a resource"},
	"oauth_grants_deleted":     {"stays", "the same on a soft delete (the engine's delete of a grant)"},
	"signing_key_life":         {"stays", "the guard of the life of a key (never back, never a new retire_at): the JWKS timing needs the database to hold it"},
	"signing_key_kept":         {"stays", "a key is never deleted; the same guard"},
	"api_keys_minter_check":    {"stays", "locks the minting token in the transaction of the insert, refuses a token that is gone and holds the key's scopes and audience within the token's: core's create makes the key and the Hook only names the token, so the database is the one place of the bound (migration 20261231000003)"},
	"api_keys_activator_check": {"stays", "the same check on the move of a key from pending to active, in the transaction of core's activate"},
}

var fencePhases = []string{"key mint", "grants", "clients", "keys", "signing keys", "users", "CLI", "stays"}

// triggerStmt finds, in the order of the text, the creation or the drop of a trigger: its verb, its name, the table.
var triggerStmt = regexp.MustCompile(`(?is)\b(create\s+(?:or\s+replace\s+)?(?:constraint\s+)?trigger|drop\s+trigger(?:\s+if\s+exists)?)\s+"?([a-z_][a-z0-9_]*)"?.*?\bon\s+(?:public\.)?"?([a-z_][a-z0-9_]*)"?`)

// triggersOn returns the names of the triggers that statements, taken in order, leave on the tables in tables.
func triggersOn(tables map[string]bool, statements ...string) map[string]string {
	live := map[string]string{}
	for _, s := range statements {
		for _, m := range triggerStmt.FindAllStringSubmatch(s, -1) {
			name, table := strings.ToLower(m[2]), strings.ToLower(m[3])
			if strings.HasPrefix(strings.ToLower(m[1]), "drop") {
				delete(live, name)
			} else if tables[table] {
				live[name] = table
			}
		}
	}
	return live
}

// declaredTables reads the keys of the table `tables` of internal/z0vet/wrote: the tables of the declared resources. It is a nested module,
// so this module cannot import it.
func declaredTables(t *testing.T) map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../z0vet/wrote/wrote.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok && len(vs.Names) == 1 && vs.Names[0].Name == "tables" && len(vs.Values) == 1 {
			for _, e := range vs.Values[0].(*ast.CompositeLit).Elts {
				if s, err := strconv.Unquote(e.(*ast.KeyValueExpr).Key.(*ast.BasicLit).Value); err == nil {
					out[s] = true
				}
			}
		}
		return true
	})
	if len(out) == 0 {
		t.Fatal("no tables read from internal/z0vet/wrote/wrote.go")
	}
	return out
}

// migrationTriggers is the union, over the migration directories of every module, of the triggers each leaves on a declared table.
func migrationTriggers(t *testing.T, tables map[string]bool) map[string]string {
	t.Helper()
	dirs := map[string][]string{}
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (strings.HasPrefix(d.Name(), ".") && p != "../.." || d.Name() == "_archive" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".sql") && filepath.Base(filepath.Dir(p)) == "migrations" {
			dirs[filepath.Dir(p)] = append(dirs[filepath.Dir(p)], p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) < 2 {
		t.Fatalf("migration directories found: %d, want those of contrib/identity and examples/identity", len(dirs))
	}
	all := map[string]string{}
	for _, files := range dirs {
		sort.Strings(files) // the names begin with their timestamp: the order they run in
		var texts []string
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			texts = append(texts, string(b))
		}
		for name, table := range triggersOn(tables, texts...) {
			all[name] = table
		}
	}
	return all
}

func TestEveryTriggerOnADeclaredTableIsNamedWithItsPhase(t *testing.T) {
	t.Parallel()
	found := migrationTriggers(t, declaredTables(t))
	var bad []string
	for name, table := range found {
		if _, ok := fencedTriggers[name]; !ok {
			bad = append(bad, "the migrations leave the trigger "+name+" on "+table+", the table of a declared resource: add it to fencedTriggers with the phase that drops it")
		}
	}
	for name, f := range fencedTriggers {
		if _, ok := found[name]; !ok {
			bad = append(bad, "fencedTriggers names "+name+", which no migration leaves on a declared table: delete the entry")
		}
		if !slices.Contains(fencePhases, f.Phase) {
			bad = append(bad, "fencedTriggers: "+name+" has the phase "+strconv.Quote(f.Phase)+", not one of "+strings.Join(fencePhases, ", "))
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Error("\n" + strings.Join(bad, "\n"))
	}
}

// A trigger that a later migration drops is no longer there (the stale entry is then reported), one on a table of the app's own is not fenced,
// and the drop that comes before its create in one file leaves the trigger.
func TestTheTriggerScanFollowsTheDrops(t *testing.T) {
	t.Parallel()
	tables := map[string]bool{"api_keys": true}
	got := triggersOn(tables,
		"CREATE TRIGGER a BEFORE INSERT ON public.api_keys FOR EACH ROW EXECUTE FUNCTION f();\nCREATE TRIGGER b AFTER UPDATE OF x ON notes FOR EACH ROW EXECUTE FUNCTION f();",
		"DROP TRIGGER IF EXISTS a ON api_keys; DO $$ BEGIN DROP TRIGGER IF EXISTS c ON api_keys; CREATE TRIGGER c BEFORE DELETE ON api_keys FOR EACH ROW EXECUTE FUNCTION f(); END $$;",
	)
	if len(got) != 1 || got["c"] != "api_keys" {
		t.Errorf("got %v, want only c on api_keys", got)
	}
}

// A CREATE CONSTRAINT TRIGGER is a trigger too (it can be deferred): the scan finds it.
func TestTheTriggerScanFindsAConstraintTrigger(t *testing.T) {
	t.Parallel()
	got := triggersOn(map[string]bool{"api_keys": true}, "CREATE CONSTRAINT TRIGGER d AFTER INSERT ON api_keys DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION f();",
		"CREATE OR REPLACE CONSTRAINT TRIGGER e AFTER INSERT ON api_keys FOR EACH ROW EXECUTE FUNCTION f();")
	if len(got) != 2 || got["d"] != "api_keys" || got["e"] != "api_keys" {
		t.Errorf("got %v, want d and e on api_keys", got)
	}
}
