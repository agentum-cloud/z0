// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"ariga.io/atlas/schemahcl"
	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"ariga.io/atlas/sql/sqlcheck"
	"ariga.io/atlas/sql/sqlclient"

	"github.com/agentum-cloud/z0/internal/model"
)

// irreversible is what Atlas does not inspect or plan: the values of an enum, views (but z0's own, see outboxView), functions, procedures, DO blocks and the data
// (a WITH starts a statement that writes rows). A file of the
// undone ones that holds one has no complete undo, so Down refuses instead of writing a file that looks complete.
var irreversible = regexp.MustCompile(`(?is)^\s*(alter\s+type\s+\S+\s+add\s+value|(create|alter|drop)\s+(or\s+replace\s+)?((temp|temporary|recursive|materialized)\s+)*(view|function|procedure)\b|insert\b|update\b|delete\b|truncate\b|with\b|do\b)`)

// outboxView is the statement of the view z0 owns (model.OutboxView, in whatever text a release wrote it): derived from z0_outbox, so Down
// reverses it itself (undoView) and is not stopped by it.
var outboxView = regexp.MustCompile(`(?is)^\s*create\s+(or\s+replace\s+)?view\s+` + model.OutboxViewName + `\b`)

// outboxViewDrop is the DROP VIEW IF EXISTS that a diff of the outbox starts with (dropOutboxView).
var outboxViewDrop = regexp.MustCompile(`(?is)^\s*drop\s+view\s+(if\s+exists\s+)?` + model.OutboxViewName + `\b`)

// revisionFunc and revisionTrigger are the function and the trigger of the revision of an outbox row (model.OutboxRevision), z0's own as the
// view is; dropRevisionTrigger is the DROP an undo that changes the table starts with.
var (
	revisionFunc    = regexp.MustCompile(`(?is)^\s*create\s+(or\s+replace\s+)?function\s+z0_outbox_revision\b`)
	revisionTrigger = regexp.MustCompile(`(?is)^\s*create\s+(or\s+replace\s+)?trigger\s+z0_outbox_revision\b`)
)

const dropRevisionTrigger = "DROP TRIGGER IF EXISTS z0_outbox_revision ON z0_outbox"

// errNoUndo: Atlas sees no change, or has no statement for one, so there is no file to write that would look complete.
var errNoUndo = errors.New("migrate down: Atlas has no statement that undoes these files (a trigger, a policy, a grant, a sequence, a domain, an extension and a statement that changes no table are not planned); write the way back by hand")

// ErrSetup marks what is wrong with the command line or the directory of Down, not with the work: the caller exits 2.
var ErrSetup = errors.New("migrate down")

// Destructive is a statement of the down file that loses or may lose data, with the reason Lint gives.
type Destructive struct {
	Line int // the line in the file that was not written
	Text string
}

// Down writes the file that goes back over the n latest migration files of cfg.Dir (n >= 1): the plan from the state the whole directory
// makes to the state the files before them make, computed on the development database, which is left as found. The declarations
// are not read. The file is dir/down/<timestamp>_<name>.down.sql, outside the hashed directory, and z0 never applies it. Each
// statement that the analyzers of Atlas flag (what Lint reports: a dropped table or column) and each change of the type of a column
// (which Lint does not report) is marked `-- DESTRUCTIVE`; with none allowed
// and one found Down writes nothing and returns them. It returns the path. An empty plan is an error, not "nothing to undo": a trigger or a grant is no change Atlas sees.
func Down(ctx context.Context, cfg Config, name string, n int, allow bool) (string, []Destructive, error) {
	if !nameRE.MatchString(name) {
		return "", nil, fmt.Errorf("%w: name %q: use lower-case letters, digits and _", ErrSetup, name)
	}
	dir, err := openDir(cfg.Dir)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrSetup, err)
	}
	files, err := dir.Files()
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrSetup, err)
	}
	if n < 1 || n > len(files) {
		return "", nil, fmt.Errorf("%w: -n %d: the directory has %d files", ErrSetup, n, len(files))
	}
	db, drv, err := openDev(cfg.DevURL)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = db.Close() }()
	restore, err := drv.Snapshot(ctx)
	if _, ok := errors.AsType[*migrate.NotCleanError](err); ok {
		return "", nil, fmt.Errorf("the development database holds tables of its own (%w): use an empty one, it is replayed and wiped", err)
	}
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = restore(context.WithoutCancel(ctx)) }()
	cur, err := beforeHistory(ctx, drv, cfg.Platform)
	if err != nil {
		return "", nil, err
	}
	keep := len(files) - n
	before := cur // the state the files before the undone ones make
	for i, f := range files {
		if i == keep {
			before = cur
		}
		if _, cur, err = replay(ctx, drv, cur, f, false); err != nil {
			return "", nil, err
		}
	}
	if err := refuseIrreversible(files[keep:]); err != nil {
		return "", nil, err
	}
	// ponytail: the one schema "public", like Realm.
	pc := concurrent{Driver: drv}
	changes, err := pc.SchemaDiff(cur.Schemas[0], before.Schemas[0])
	if err != nil {
		return "", nil, err
	}
	if len(changes) == 0 {
		return "", nil, errNoUndo
	}
	noQualifier := ""
	p, err := pc.PlanChanges(ctx, name, changes, func(o *migrate.PlanOptions) { o.SchemaQualifier, o.Indent = &noQualifier, "  " })
	if err != nil {
		return "", nil, err
	}
	if len(p.Changes) == 0 {
		return "", nil, errNoUndo
	}
	if err := undoView(p, changes, files[:keep]); err != nil {
		return "", nil, err
	}
	var undone []string
	for _, f := range files[keep:] {
		undone = append([]string{f.Name()}, undone...)
	}
	var b strings.Builder
	b.WriteString("-- Written by migrate down. z0 never applies it: apply it with your own tool, then revert these files and the code that needs them.\n")
	b.WriteString("-- undoes: " + strings.Join(undone, ", ") + "\n")
	b.WriteString("-- Your tool's table of applied migrations must be rolled back by that tool.\n")
	for _, d := range p.Directives {
		b.WriteString(d + "\n")
	}
	for _, c := range p.Changes {
		fmt.Fprintf(&b, "\n-- %s\n%s;\n", c.Comment, c.Cmd)
	}
	text := b.String()
	// The statements run on the development database, which holds the state the whole directory makes, for the analyzers.
	azs, err := sqlcheck.AnalyzerFor(postgres.DriverName, &schemahcl.Resource{})
	if err != nil {
		return "", nil, err
	}
	f := migrate.NewLocalFile("the planned undo", []byte(text))
	sf, _, err := replay(ctx, drv, cur, f, true)
	if err != nil {
		return "", nil, err
	}
	ds, err := analyze(ctx, &sqlclient.Client{Name: postgres.DriverName, DB: db, Driver: drv}, azs, sf, f)
	if err != nil {
		return "", nil, err
	}
	ds = append(ds, typeChanges(sf, f)...)
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Line < ds[j].Line }) // the marks go in from the last line up: that needs the order
	if len(ds) > 0 && !allow {
		out := make([]Destructive, len(ds))
		for i, d := range ds {
			out[i] = Destructive{Line: d.Line, Text: d.Code + " " + d.Text}
		}
		return "", out, nil
	}
	lines := strings.Split(text, "\n")
	for i := len(ds) - 1; i >= 0; i-- { // from the last line up, so the lines above keep their numbers
		d := ds[i]
		lines = append(lines[:d.Line-1], append([]string{"-- DESTRUCTIVE: " + d.Code + " " + d.Text}, lines[d.Line-1:]...)...)
	}
	path, err := writeDown(cfg.Dir, name, lines)
	return path, nil, err
}

// undoView makes the plan p of the undo carry z0's raw SQL of the outbox (outboxRaw: the view outbox_messages, the function and the trigger of
// the revision) with the table it belongs to: a plan that changes or drops z0_outbox starts with DROP VIEW IF EXISTS (the table cannot change
// under a view that reads its columns) and the DROP of the trigger (whose function may name a column the undo drops), and when the table
// remains ends with each statement as the files before the undone ones last wrote it (none when they wrote none: it did not exist then).
// Atlas plans tables only.
func undoView(p *migrate.Plan, changes []schema.Change, before []migrate.File) error {
	if !touchesOutbox(changes) && !dropsOutbox(changes) {
		return nil
	}
	// PlanChanges wrote a DROP and the current raw SQL for a changed table: the undo has its own, the text the earlier files wrote
	p.Changes = slices.DeleteFunc(p.Changes, func(c *migrate.Change) bool {
		return c.Cmd == dropOutboxView || slices.ContainsFunc(outboxRaw(), func(r *migrate.Change) bool { return r.Cmd == c.Cmd })
	})
	drops := []*migrate.Change{{Cmd: dropOutboxView, Comment: "drop view " + model.OutboxViewName}, {Cmd: dropRevisionTrigger, Comment: "drop the trigger of the revision"}}
	p.Changes = append(drops, p.Changes...)
	if dropsOutbox(changes) {
		return nil
	}
	raw := []*regexp.Regexp{outboxView, revisionFunc, revisionTrigger}
	last := make([]string, len(raw))
	for _, f := range before {
		stmts, err := f.StmtDecls()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrSetup, err)
		}
		for _, st := range stmts {
			for i, re := range raw {
				if re.MatchString(st.Text) {
					last[i] = strings.TrimSuffix(strings.TrimSpace(st.Text), ";")
				}
			}
		}
	}
	for i, text := range last {
		if text != "" {
			p.Changes = append(p.Changes, &migrate.Change{Cmd: text, Comment: outboxRaw()[i].Comment})
		}
	}
	return nil
}

// dropsOutbox says the changes drop the table of the outbox.
func dropsOutbox(changes []schema.Change) bool {
	for _, c := range changes {
		if d, ok := c.(*schema.DropTable); ok && d.T.Name == model.OutboxTable.Name {
			return true
		}
	}
	return false
}

// refuseIrreversible is an error when one of the files holds a statement Atlas does not plan the undo of.
func refuseIrreversible(files []migrate.File) error {
	for _, f := range files {
		stmts, err := f.StmtDecls()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrSetup, err)
		}
		for _, st := range stmts {
			if irreversible.MatchString(st.Text) && !outboxView.MatchString(st.Text) && !outboxViewDrop.MatchString(st.Text) && !revisionFunc.MatchString(st.Text) {
				return fmt.Errorf("migrate down cannot undo %s: it holds %.60q, and a view, a function, an enum value or a change of data is not planned; write that part by hand", f.Name(), strings.Join(strings.Fields(st.Text), " "))
			}
		}
	}
	return nil
}

// writeDown creates dir/down/<timestamp>_<name>.down.sql with the lines and returns its path.
func writeDown(dir, name string, lines []string) (string, error) {
	path := filepath.Join(dir, "down")
	if err := os.MkdirAll(path, 0o755); err != nil { // #nosec G301 -- a directory of the migrations of the project, readable like the others
		return "", err
	}
	path = filepath.Join(path, time.Now().UTC().Format("20060102150405")+"_"+name+".down.sql")
	// O_EXCL: the name has the resolution of a second, and a file written before is an undo the operator may hold, not to be overwritten.
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // #nosec G302 G304 -- a migration file of the project, readable like the others; dir is the operator's
	if errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("migrate down: %s exists: wait a second or use another NAME", path)
	}
	if err != nil {
		return "", err
	}
	_, err = w.WriteString(strings.Join(lines, "\n"))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	return path, err
}

// typeChanges marks every statement that changes the type of a column: Atlas's analyzers see none of them, and one can round the data
// (numeric(20,8) to numeric(12,4)), reject it (bigint to integer, a shorter varchar) or reinterpret it (timestamp to timestamptz).
// Conservative: a type change is destructive here, whatever its width.
func typeChanges(sf *sqlcheck.File, f migrate.File) []Diagnostic {
	var out []Diagnostic
	for _, c := range sf.Changes {
		for _, ch := range c.Changes {
			mt, ok := ch.(*schema.ModifyTable)
			if !ok {
				continue
			}
			for _, mc := range mt.Changes {
				if m, ok := mc.(*schema.ModifyColumn); ok && m.Change.Is(schema.ChangeType) {
					out = append(out, Diagnostic{File: f.Name(), Code: "TC101", Text: fmt.Sprintf("Changing the type of column %q of table %q may lose, reject or reinterpret data", m.To.Name, mt.T.Name), Line: 1 + bytes.Count(f.Bytes()[:min(c.Stmt.Pos, len(f.Bytes()))], []byte("\n"))})
				}
			}
		}
	}
	return out
}

// The installer is outside the numbered files, even when undoing all of them.
func beforeHistory(ctx context.Context, drv migrate.Driver, platform string) (*schema.Realm, error) {
	cur, err := inspect(ctx, drv)
	if err != nil {
		return nil, err
	}
	if platform != "" {
		_, cur, err = replay(ctx, drv, cur, migrate.NewLocalFile(platformFirst, []byte(platform)), false)
	}
	return cur, err
}
