// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/model"
)

// Config says where the migration files are and which database replays them.
// The development database is scratch: it must hold no table of its own, and
// every replay leaves it as it found it. z0 applies nothing to any other one.
type Config struct {
	Dir    string // the migration directory (Atlas format: <timestamp>_<name>.sql and atlas.sum)
	DevURL string // a PostgreSQL URL of the development database
	SQL    []Raw  // the plugins' SQL files: each is written after the tables when the directory lacks its digest
}

var nameRE = regexp.MustCompile(`^[a-z0-9_]+$`)

// Diff replays the directory on the development database, compares what it
// made to the declarations rs, and when they differ writes the file that
// closes the gap and updates atlas.sum. It returns the file's name, or "" when
// the directory already reaches rs. The text is for a person to read and the
// team's tool to apply.
func Diff(ctx context.Context, cfg Config, rs []model.Resource, name string, extra ...model.Table) (string, error) {
	if !nameRE.MatchString(name) {
		return "", fmt.Errorf("migration name %q: use lower-case letters, digits and _", name)
	}
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil { // #nosec G301 -- the migrations directory of the project, readable like the others
		return "", err
	}
	plan, dir, err := plan(ctx, cfg, rs, name, extra)
	if err != nil || plan == nil {
		return "", err
	}
	files, err := migrate.DefaultFormatter.Format(plan)
	if err != nil {
		return "", err
	}
	f := files[0]
	if err := dir.WriteFile(f.Name(), f.Bytes()); err != nil {
		return "", err
	}
	sum, err := dir.Checksum()
	if err != nil {
		return "", err
	}
	return f.Name(), migrate.WriteSumFile(dir, sum)
}

// Hash writes atlas.sum for the files of dir as they are: how a person blesses a hand-written file (an extension, a
// trigger, a row-level security policy: what Atlas cannot write) that Check would refuse as a checksum mismatch. It
// reads the directory and writes only atlas.sum; a directory with no file gets the sum of none.
func Hash(dir string) error {
	d, err := migrate.NewLocalDir(dir)
	if err != nil {
		return err
	}
	sum, err := d.Checksum()
	if err != nil {
		return err
	}
	return migrate.WriteSumFile(d, sum)
}

// Check fails when atlas.sum does not match the files (one was edited by hand),
// when a file does not replay, or when the directory does not yet reach rs;
// the error then lists what is missing.
func Check(ctx context.Context, cfg Config, rs []model.Resource, extra ...model.Table) error {
	p, _, err := plan(ctx, cfg, rs, "check", extra)
	if err != nil || p == nil {
		return err
	}
	var b strings.Builder
	for _, c := range p.Changes {
		b.WriteString("\n  " + c.Comment)
	}
	return fmt.Errorf("the migrations do not reach the declarations, run diff:%s", b.String())
}

// plan returns nil when the directory replayed on the development database is
// the Realm of rs.
func plan(ctx context.Context, cfg Config, rs []model.Resource, name string, extra []model.Table) (*migrate.Plan, migrate.Dir, error) {
	realm, err := Realm(rs, extra...)
	if err != nil {
		return nil, nil, err
	}
	ss, err := open(cfg)
	if err != nil {
		return nil, nil, err
	}
	defer ss.close()
	own := declared(rs)
	if err := normalize(ctx, ss.db, realm.Schemas[0], own); err != nil {
		return nil, nil, err
	}
	dir, drv := ss.dir, ss.drv
	// ponytail: the one schema "public", like Realm; take the schema from the Config when an app keeps its tables in another.
	p, err := migrate.NewPlanner(concurrent{drv, generatedColumns(rs), fieldDefaults(rs), own}, dir, migrate.PlanWithSchemaQualifier(""), migrate.PlanWithIndent("  ")).
		PlanSchema(ctx, name, migrate.Schema(realm.Schemas[0]))
	var (
		clean *migrate.NotCleanError
		bad   *migrate.StmtExecError
	)
	switch {
	case errors.Is(err, migrate.ErrNoPlan): // no table to change: the plugins' files may still be stale
		p = nil
	case errors.As(err, &clean):
		return nil, nil, fmt.Errorf("the development database holds tables of its own (%w): use an empty one, it is replayed and wiped", err)
	case errors.As(err, &bad):
		return nil, nil, fmt.Errorf("the migration file %s does not replay: %w", bad.File.Name(), bad.Err)
	case err != nil:
		return nil, nil, err
	}
	stale, err := staleSQL(dir, cfg.SQL) // after the tables: a trigger names its table, a function body of SQL its columns
	if err != nil {
		return nil, nil, err
	}
	folds, err := staleFolds(dir, rs)
	if err != nil {
		return nil, nil, err
	}
	stale = append(folds, stale...) // before the plugins' files: a plugin's text runs from its mark to the end of the file (staleSQL)
	if len(stale) > 0 {
		if p == nil {
			p = &migrate.Plan{Name: name}
		}
		p.Changes = append(p.Changes, stale...)
	}
	return p, dir, nil
}

// foldMark is the comment Diff writes before the statement that empties the column of a GeneratedAs fold (model.Field.FoldFrom): the table,
// the column and the field it folds, "-" once the column is no fold. The database does not hold which field a fold reads; the directory does.
var foldMark = regexp.MustCompile(`(?m)^-- Z0:fold (\S+)\.(\S+) (\S+)$`)

// staleFolds is the changes for each fold whose field is not the last mark the directory holds for its column (a new fold, a fold of
// another field, a plain column become a fold): one UPDATE that sets the column NULL, with a new version, where it holds a value. The start
// folds the rows it leaves NULL (postgres BackfillFolds), so a change of what a fold reads is refolded once, after the migration that makes
// it, and no start reads the whole table for it. A column whose last mark names a field and that is no fold now gets the mark "-" (on a
// statement that does nothing): a client may write it then, and a later fold of the same field must empty it again. A change of the app's
// Fold is no declaration a diff sees: App.RefoldSearch writes it.
func staleFolds(dir migrate.Dir, rs []model.Resource) ([]*migrate.Change, error) {
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	last := map[string]string{}
	for _, f := range files { // in the order they run
		for _, m := range foldMark.FindAllSubmatch(f.Bytes(), -1) {
			last[string(m[1])+"."+string(m[2])] = string(m[3])
		}
	}
	var out []*migrate.Change
	folds := map[string]bool{}
	for _, r := range rs {
		for _, f := range r.Fields {
			if f.FoldFrom == "" {
				continue
			}
			col := r.Plural + "." + f.Name
			if folds[col] = true; last[col] != f.FoldFrom {
				out = append(out, &migrate.Change{Cmd: fmt.Sprintf(`UPDATE %q SET %q = NULL, "version" = "version" + 1 WHERE %q IS NOT NULL`, r.Plural, f.Name, f.Name),
					Comment: "Z0:fold " + col + " " + f.FoldFrom})
			}
		}
	}
	for _, col := range slices.Sorted(maps.Keys(last)) {
		if !folds[col] && last[col] != "-" {
			out = append(out, &migrate.Change{Cmd: "SELECT 1", Comment: "Z0:fold " + col + " -"})
		}
	}
	return out, nil
}

// concurrent makes the index a diff adds to a table that already exists a CREATE INDEX CONCURRENTLY, which
// takes no lock that blocks writes, in a file that runs outside a transaction (PostgreSQL refuses the statement in one).
// The indexes of a table the diff creates are built with it, in the same file, and stay plain.
type concurrent struct {
	migrate.Driver
	gen  map[string][]string          // the Generated columns by table: their default and expression are not z0's to change
	defs map[string]map[string]string // the Default of a field as a SQL literal, by table and column (fieldDefaults)
	own  map[string]map[string]bool   // the generated columns and the checks the declarations write in the grammar (declared)
}

// fieldDefaults lists, by table and column, the Default of each field that has one as a SQL literal of the value a record holds
// (model.DefaultValue): a string quoted, a bool, an integer. A Secret field (its column holds a seal) and a Default of any other form have
// none, so a NOT NULL column of them is added as before.
func fieldDefaults(rs []model.Resource) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, r := range rs {
		for _, f := range r.Fields {
			lit := ""
			switch v := model.DefaultValue(f).(type) {
			case string:
				lit = "'" + strings.ReplaceAll(v, "'", "''") + "'"
			case bool:
				lit = strconv.FormatBool(v)
			case json.Number:
				if _, err := v.Int64(); err == nil {
					lit = v.String()
				}
			}
			if lit == "" || f.Secret {
				continue
			}
			if out[r.Plural] == nil {
				out[r.Plural] = map[string]string{}
			}
			out[r.Plural][f.Name] = lit
		}
	}
	return out
}

// fillDefaults gives each NOT NULL column that changes add to a table that exists, and that has no default, the Default of its field
// (D189): PostgreSQL then adds it filled, with no rewrite of the table, where with none a table with rows refuses it. It returns the
// statements that drop each such default again after the add, so the table holds no default at rest, as Realm declares it (the drift check
// at the start compares the two). The drops come at the end of the file: a file that also builds an index CONCURRENTLY runs outside a
// transaction (atlas:txmode none), so a failure between an add and its drop leaves that default at rest, which the drift check then reports.
func (d concurrent) fillDefaults(changes []schema.Change) []*migrate.Change {
	var drops []*migrate.Change
	for _, c := range changes {
		m, ok := c.(*schema.ModifyTable)
		if !ok {
			continue
		}
		for _, mc := range m.Changes {
			a, ok := mc.(*schema.AddColumn)
			if !ok || a.C.Type == nil || a.C.Type.Null || a.C.Default != nil {
				continue
			}
			lit, ok := d.defs[m.T.Name][a.C.Name]
			if !ok {
				continue
			}
			a.C.Default = &schema.RawExpr{X: lit}
			drops = append(drops, &migrate.Change{
				Cmd:     fmt.Sprintf("ALTER TABLE %q ALTER COLUMN %q DROP DEFAULT", m.T.Name, a.C.Name),
				Comment: fmt.Sprintf("drop the default that filled %q.%q", m.T.Name, a.C.Name),
			})
		}
	}
	return drops
}

func (d concurrent) SchemaDiff(from, to *schema.Schema, opts ...schema.DiffOption) ([]schema.Change, error) {
	matchGenerated(from, to, d.gen)
	matchUniques(from, to) // an index or constraint written by hand that enforces the declared tuple is it, whatever its name
	exprs := exprChanges(from, to)
	for _, c := range exprs {
		if c.plain {
			return nil, fmt.Errorf("the column %q of the table %q holds values and is not generated: PostgreSQL cannot make an existing column generated, so declare a new field", c.column, c.table)
		}
	}
	changes, err := d.Driver.SchemaDiff(from, to, opts...)
	if err != nil {
		return nil, err
	}
	for _, c := range exprs {
		changes = append(changes, setExpression{exprChange: c})
	}
	changes = checkChanges(from, to, d.own, changes)
	for _, c := range changes {
		if m, ok := c.(*schema.ModifyTable); ok {
			for _, mc := range m.Changes {
				// ponytail: an exclusion is a constraint, added by ALTER TABLE: PostgreSQL has no CONCURRENTLY for it, so the table is
				// locked while it is built (a module's small table; a big one would add the unique index and drop the constraint by hand).
				if a, ok := mc.(*schema.AddIndex); ok && !isExclude(a.I) {
					a.Extra = append(a.Extra, &postgres.Concurrently{})
				}
			}
		}
	}
	return changes, nil
}

func (d concurrent) PlanChanges(ctx context.Context, name string, changes []schema.Change, opts ...migrate.PlanOption) (*migrate.Plan, error) {
	var sets []*migrate.Change
	set := map[string]bool{} // the tables whose expression is set
	changes = slices.DeleteFunc(slices.Clone(changes), func(c schema.Change) bool {
		s, is := c.(setExpression)
		if is {
			sets, set[s.table] = append(sets, s.statement()), true
		}
		return is
	})
	deferExclusions(changes)
	drops := d.fillDefaults(changes)
	changes, late := dropsAfter(changes, set)
	p, err := d.Driver.PlanChanges(ctx, name, changes, opts...)
	if err != nil {
		return nil, err
	}
	p.Changes = append(p.Changes, sets...)
	if len(late) > 0 {
		after, err := d.Driver.PlanChanges(ctx, name, late, opts...)
		if err != nil {
			return nil, err
		}
		p.Changes = append(p.Changes, after.Changes...)
	}
	p.Changes = append(p.Changes, drops...)
	changes = append(changes, late...)
	for _, c := range p.Changes {
		if strings.HasPrefix(c.Cmd, "CREATE INDEX CONCURRENTLY") || strings.HasPrefix(c.Cmd, "CREATE UNIQUE INDEX CONCURRENTLY") {
			p.AddDirectiveOnce("-- atlas:txmode none")
			break
		}
	}
	if touchesOutbox(changes) { // Atlas plans tables only: the view the outbox_message resource reads goes first (a view that reads a column keeps it from a change of its type or its drop), and is written after the tables, from the one const
		p.Changes = append([]*migrate.Change{{Cmd: dropOutboxView, Comment: "drop view " + model.OutboxViewName}}, p.Changes...)
		p.Changes = append(p.Changes, outboxRaw()...)
	}
	return p, nil
}

// outboxRaw is the raw SQL z0 writes after the tables of the outbox: the view, then the function and the trigger of the revision.
func outboxRaw() []*migrate.Change {
	return []*migrate.Change{
		{Cmd: model.OutboxView, Comment: "create or replace view " + model.OutboxViewName},
		{Cmd: model.OutboxRevision, Comment: "the revision of an outbox row: every update raises it"},
		{Cmd: model.OutboxRevisionTrigger, Comment: "the trigger of the revision"},
	}
}

// dropOutboxView is the first statement of a diff or an undo that touches the outbox: the view is made again after the tables.
const dropOutboxView = "DROP VIEW IF EXISTS " + model.OutboxViewName

// touchesOutbox says the changes create or alter the table of the outbox.
func touchesOutbox(changes []schema.Change) bool {
	for _, c := range changes {
		switch c := c.(type) {
		case *schema.AddTable:
			if c.T.Name == model.OutboxTable.Name {
				return true
			}
		case *schema.ModifyTable:
			if c.T.Name == model.OutboxTable.Name {
				return true
			}
		}
	}
	return false
}

// session is the migration directory, checked, and the development database of a Config.
type session struct {
	dir migrate.Dir
	db  *sql.DB
	drv migrate.Driver
}

// open checks the directory (atlas.sum against the files) and opens the development database.
func open(cfg Config) (*session, error) {
	dir, err := openDir(cfg.Dir)
	if err != nil {
		return nil, err
	}
	db, drv, err := openDev(cfg.DevURL)
	if err != nil {
		return nil, err
	}
	return &session{dir, db, drv}, nil
}

// openDir opens the migration directory and checks atlas.sum against its files.
func openDir(path string) (migrate.Dir, error) {
	dir, err := migrate.NewLocalDir(path)
	if err != nil {
		return nil, err
	}
	if err := migrate.Validate(dir); err != nil {
		return nil, fmt.Errorf("migration directory %s: %w (was a file edited by hand?)", path, err)
	}
	return dir, nil
}

func (s *session) close() { _ = s.db.Close() }

// openDev opens the development database and Atlas's PostgreSQL driver on it.
func openDev(url string) (*sql.DB, migrate.Driver, error) {
	pc, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, nil, errors.New("the development database URL does not parse")
	}
	db := stdlib.OpenDB(*pc)
	drv, err := postgres.Open(db)
	if err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	return db, drv, nil
}
