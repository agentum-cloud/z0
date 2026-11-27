package migrate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"ariga.io/atlas/schemahcl"
	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	_ "ariga.io/atlas/sql/postgres/postgrescheck" // registers the analyzers of PostgreSQL
	"ariga.io/atlas/sql/schema"
	"ariga.io/atlas/sql/sqlcheck"
	"ariga.io/atlas/sql/sqlclient"

	"github.com/agentum-cloud/z0/internal/model"
)

// Diagnostic is one finding of Lint, with the code Atlas gives it (DS103 drops
// a column, MF103 adds a NOT NULL column that has no default, and so on).
type Diagnostic struct {
	File string // the migration file
	Code string
	Text string
	Line int // the line of the statement in the file
}

// Lint analyzes the n latest migration files of cfg.Dir (all when n <= 0) the
// way `atlas migrate lint` does: the destructive, data-dependent, incompatible
// and constraint-drop analyzers of PostgreSQL, on the development database. A
// finding is no error: the caller decides what to do with it.
//
// ponytail: no SQL parser is given to the analyzers, so a NOT NULL column added
// after an UPDATE that fills it is still reported; the caller reads the text.
func Lint(ctx context.Context, cfg Config, n int) ([]Diagnostic, error) {
	dir, err := migrate.NewLocalDir(cfg.Dir)
	if err != nil {
		return nil, err
	}
	if err := migrate.Validate(dir); err != nil {
		return nil, fmt.Errorf("migration directory %s: %w (was a file edited by hand?)", cfg.Dir, err)
	}
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	db, drv, err := openDev(cfg.DevURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	restore, err := drv.Snapshot(ctx)
	var clean *migrate.NotCleanError
	if errors.As(err, &clean) {
		return nil, fmt.Errorf("the development database holds tables of its own (%v): use an empty one, it is replayed and wiped", err)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = restore(context.WithoutCancel(ctx)) }()
	azs, err := sqlcheck.AnalyzerFor(postgres.DriverName, &schemahcl.Resource{})
	if err != nil {
		return nil, err
	}
	var (
		out   []Diagnostic
		dev   = &sqlclient.Client{Name: postgres.DriverName, DB: db, Driver: drv}
		first int // the files before it only build the state
	)
	if n > 0 {
		first = max(len(files)-n, 0)
	}
	cur, err := inspect(ctx, drv)
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		stmts, err := migrate.FileStmtDecls(drv, f)
		if err != nil {
			return nil, err
		}
		sf := &sqlcheck.File{File: f, From: cur}
		for _, s := range stmts {
			if _, err := drv.ExecContext(ctx, s.Text); err != nil {
				return nil, fmt.Errorf("the migration file %s does not replay: %w", f.Name(), err)
			}
			if i < first {
				continue
			}
			next, err := inspect(ctx, drv)
			if err != nil {
				return nil, err
			}
			ch, err := drv.RealmDiff(cur, next)
			if err != nil {
				return nil, err
			}
			sf.Changes = append(sf.Changes, &sqlcheck.Change{Changes: ch, Stmt: s})
			cur = next
		}
		if i < first {
			if cur, err = inspect(ctx, drv); err != nil {
				return nil, err
			}
			continue
		}
		sf.To = cur
		for _, az := range azs {
			var reports []sqlcheck.Report
			p := &sqlcheck.Pass{File: sf, Dev: dev, Reporter: sqlcheck.ReportWriterFunc(func(r sqlcheck.Report) { reports = append(reports, r) })}
			// An analyzer that found something returns an error too, to make
			// Atlas's command exit non-zero; a lone error is a real failure.
			if err := az.Analyze(ctx, p); err != nil && len(reports) == 0 {
				return nil, err
			}
			for _, r := range reports {
				for _, d := range r.Diagnostics {
					out = append(out, Diagnostic{File: f.Name(), Code: d.Code, Text: d.Text, Line: 1 + bytes.Count(f.Bytes()[:min(d.Pos, len(f.Bytes()))], []byte("\n"))})
				}
			}
		}
	}
	return out, nil
}

func inspect(ctx context.Context, drv migrate.Driver) (*schema.Realm, error) {
	return drv.InspectRealm(ctx, &schema.InspectRealmOption{Schemas: []string{"public"}})
}

// Drift compares the tables of rs, and the table of the Idempotency-Keys, in
// the schema "public" of db with their declarations and says in words what
// differs. It only reads. A table the application owns and z0 does not declare
// is never looked at; a column or an index a table of z0 has beyond its
// declaration is reported.
func Drift(ctx context.Context, db *sql.DB, rs []model.Resource) ([]string, error) {
	realm, err := Realm(rs)
	if err != nil {
		return nil, err
	}
	want := realm.Schemas[0]
	names := make([]string, len(want.Tables))
	for i, t := range want.Tables {
		names[i] = t.Name
	}
	drv, err := postgres.Open(db)
	if err != nil {
		return nil, err
	}
	have, err := drv.InspectSchema(ctx, "public", &schema.InspectOptions{Tables: names})
	if err != nil {
		return nil, err
	}
	changes, err := drv.SchemaDiff(have, want)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range changes {
		switch c := c.(type) {
		case *schema.AddTable:
			out = append(out, fmt.Sprintf("table %q is missing", c.T.Name))
		case *schema.ModifyTable:
			for _, m := range c.Changes {
				out = append(out, driftOf(c.T.Name, m))
			}
		default:
			out = append(out, fmt.Sprintf("the schema differs: %T", c))
		}
	}
	return out, nil
}

func driftOf(table string, c schema.Change) string {
	switch c := c.(type) {
	case *schema.AddColumn:
		return fmt.Sprintf("column %q of table %q is missing", c.C.Name, table)
	case *schema.DropColumn:
		return fmt.Sprintf("column %q of table %q is not declared", c.C.Name, table)
	case *schema.ModifyColumn:
		s := fmt.Sprintf("column %q of table %q differs", c.From.Name, table)
		if c.Change.Is(schema.ChangeType) {
			s += fmt.Sprintf(": the type is %s, declared %s", typeOf(c.From), typeOf(c.To))
		}
		if c.Change.Is(schema.ChangeNull) {
			s += fmt.Sprintf(": nullable is %t, declared %t", c.From.Type.Null, c.To.Type.Null)
		}
		return s
	case *schema.AddIndex:
		return fmt.Sprintf("index %q of table %q is missing", c.I.Name, table)
	case *schema.DropIndex:
		return fmt.Sprintf("index %q of table %q is not declared", c.I.Name, table)
	case *schema.ModifyIndex:
		return fmt.Sprintf("index %q of table %q differs", c.From.Name, table)
	}
	return fmt.Sprintf("table %q differs: %T", table, c)
}

func typeOf(c *schema.Column) string {
	if s, err := postgres.FormatType(c.Type.Type); err == nil {
		return s
	}
	return c.Type.Raw
}
