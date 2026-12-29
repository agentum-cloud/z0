// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"ariga.io/atlas/schemahcl"
	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	_ "ariga.io/atlas/sql/postgres/postgrescheck" // registers the analyzers of PostgreSQL
	"ariga.io/atlas/sql/schema"
	"ariga.io/atlas/sql/sqlcheck"
	"ariga.io/atlas/sql/sqlclient"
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
// A file that writes a rule, a flow or an owner ([controlWrites]) is said first and alone, before anything is replayed: on a database with no rows such a statement
// may not run.
//
// ponytail: no SQL parser is given to the analyzers, so a NOT NULL column added
// after an UPDATE that fills it is still reported; the caller reads the text.
func Lint(ctx context.Context, cfg Config, n int) ([]Diagnostic, error) {
	ss, err := open(cfg)
	if err != nil {
		return nil, err
	}
	defer ss.close()
	dir, db, drv := ss.dir, ss.db, ss.drv
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	var first int // the files before it only build the state
	if n > 0 {
		first = max(len(files)-n, 0)
	}
	if ds := writesControl(files[first:], cfg.Platform != ""); len(ds) > 0 {
		return ds, nil
	}
	data := dataWrites(files[first:], cfg)
	if slices.ContainsFunc(data, func(d Diagnostic) bool { return d.Code == PrivateWrite }) {
		return data, nil
	}
	restore, err := drv.Snapshot(ctx)
	if _, ok := errors.AsType[*migrate.NotCleanError](err); ok {
		return nil, fmt.Errorf("the development database holds tables of its own (%w): use an empty one, it is replayed and wiped", err)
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
		out = data
		dev = &sqlclient.Client{Name: postgres.DriverName, DB: db, Driver: drv}
	)
	cur, err := beforeHistory(ctx, drv, cfg.Platform)
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		observe := i >= first
		sf, next, err := replay(ctx, drv, cur, f, observe)
		if err != nil {
			return out, err
		}
		cur = next
		if observe {
			ds, err := analyze(ctx, dev, azs, sf, f)
			if err != nil {
				return nil, err
			}
			out = append(out, ds...)
		}
	}
	return out, nil
}

// replay executes the statements of f on the development database, which holds cur, and returns the database's realm afterwards. With
// observe it also records the change each statement made, for the analyzers.
func replay(ctx context.Context, drv migrate.Driver, cur *schema.Realm, f migrate.File, observe bool) (*sqlcheck.File, *schema.Realm, error) {
	stmts, err := migrate.FileStmtDecls(drv, f)
	if err != nil {
		return nil, nil, err
	}
	sf := &sqlcheck.File{File: f, From: cur}
	for _, s := range stmts {
		if _, err := drv.ExecContext(ctx, s.Text); err != nil {
			return nil, nil, fmt.Errorf("%s does not replay: %w", f.Name(), err)
		}
		if !observe {
			continue
		}
		next, err := inspect(ctx, drv)
		if err != nil {
			return nil, nil, err
		}
		ch, err := drv.RealmDiff(cur, next)
		if err != nil {
			return nil, nil, err
		}
		sf.Changes = append(sf.Changes, &sqlcheck.Change{Changes: ch, Stmt: s})
		cur = next
	}
	if !observe {
		cur, err = inspect(ctx, drv)
		if err != nil {
			return nil, nil, err
		}
	}
	sf.To = cur
	return sf, cur, nil
}

// analyze runs the analyzers over the replayed file sf.
func analyze(ctx context.Context, dev *sqlclient.Client, azs []sqlcheck.Analyzer, sf *sqlcheck.File, f migrate.File) ([]Diagnostic, error) {
	var out []Diagnostic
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
	return out, nil
}

func inspect(ctx context.Context, drv migrate.Driver) (*schema.Realm, error) {
	return drv.InspectRealm(ctx, &schema.InspectRealmOption{Schemas: []string{"public"}})
}
