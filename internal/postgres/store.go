// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package postgres is the PostgreSQL Store of z0. Its tables are the ones
// migrate.DDL writes. The isolation of a transaction is chosen for its case: each choice names the anomaly it rules
// out and has a test. A write that reads across rows to decide (every write of a request, a flow step, a retention erase, the start's
// declaration, a module's issue of tokens) runs at SERIALIZABLE and is run again when PostgreSQL asks for it: Store.Do and DoRaw, Run by
// default. A read (Store.View) and a write that decides nothing, such as a count, run at REPEATABLE READ READ ONLY (Run with
// RunOptions.ReadOnly). A write that reads nothing it decides by runs at READ COMMITTED (Store.ReadCommitted, RunOptions.ReadCommitted):
// the claim, the end and the purge of z0_outbox rows, Requeue and Discard, and the heartbeat, the leave and the prune of the registry
// z0_outbox_instances; no SERIALIZABLE transaction reads either table, and a test keeps it so. The statements of an upload run there too (the
// pending row, each chunk under FOR SHARE of its file row, the stored update, the undo and the wipe): a SERIALIZABLE transaction reads z0_files
// only by id or by the sweep's age, which no fresh row matches (TestNoSerializableReadOfTheFilesMatchesAFreshRow). Every transaction Run and View begin also
// carries two bounds, local to the transaction (so they hold behind a pooler): idle_in_transaction_session_timeout and
// transaction_timeout (see Run).
package postgres

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RetryBudget is how long a write that PostgreSQL could not serialize (40001, 40P01) is run again, counted from its first run and never
// past the deadline of the request. A write whose first try already outlasts it is a timeout (model.ErrTimeout and ErrContention both), not
// a contention: the API answers 503 timeout. It is a time and not a number of runs: on a small table SERIALIZABLE's index read locks cover a page,
// so writers of different records abort each other, and ten runs left 7 to 15% of 20 such writers in contention where 30 left none. The
// value is tuning.
const RetryBudget = 2 * time.Second

// DefaultIdleInTransaction is idle_in_transaction_session_timeout of every transaction z0 begins, unless the app says otherwise (Store.IdleTimeout,
// z0.WithIdleInTransactionTimeout). z0 waits on its own transaction only for Go code between two statements (a compile, a Hook, sealing,
// encoding), which takes milliseconds; 5 s fires for a Hook that calls out, a stopped debugger or a starved pod, and ends the session (FATAL
// 25P03) so that the locks and the old snapshot it holds do not stay. At 1 s a CPU-throttled pod fails by chance; at 30 s it protects little.
const DefaultIdleInTransaction = 5 * time.Second

// HousekeepingTimeout is transaction_timeout of a transaction run under [WithHousekeeping] (the start's declaration, the hourly purges and prunes,
// the erase pass, the file sweep, the outbox runners): work no client waits for, which has no deadline of its own. A request has its own, the
// time left to its deadline. Ten minutes: the bound guards against a runaway transaction, not a slow one (an erase set of 5,000 records and the
// prune backlog of identity run past a minute under load).
const HousekeepingTimeout = 10 * time.Minute

type housekeepingKey struct{}

// WithHousekeeping is ctx for the work of the app that no client waits for: every [Run] under it that has no explicit RunOptions.Timeout is bound
// to HousekeepingTimeout, or to the time left to the deadline of ctx when that is shorter. A context with neither has no transaction_timeout of
// its own (a write of a program that gave no deadline is as long as it is, and the role's setting, if any, still holds).
func WithHousekeeping(ctx context.Context) context.Context {
	return context.WithValue(ctx, housekeepingKey{}, true)
}

func housekeeping(ctx context.Context) bool { v, _ := ctx.Value(housekeepingKey{}).(bool); return v }

// txTimeoutCode is SQLSTATE 25P04 (transaction_timeout): the server ended the session because the transaction ran past its bound.
// idleTimeoutCode is SQLSTATE 25P03 (idle_in_transaction_session_timeout): it ended it because the transaction sat idle past its bound.
const (
	txTimeoutCode   = "25P04"
	idleTimeoutCode = "25P03"
)

// limits are the two server-side bounds of a transaction, as set_config(..., true) calls for withActor's BEGIN: the idle time inside it, and, when
// withLength, its whole length: timeout when that is positive, else the time left to the deadline of ctx (a request: it ends with its client) or
// HousekeepingTimeout under [WithHousekeeping], whichever is shorter, else none. A length of 0 would turn the timeout off, so the least is 1 ms;
// both settings are an int of milliseconds, so the most is maxBound (24.8 days): a longer one would fail the BEGIN with 22023.
func limits(ctx context.Context, idle, timeout time.Duration, withLength bool) []string {
	if idle <= 0 {
		idle = DefaultIdleInTransaction
	}
	sets := []string{fmt.Sprintf("set_config('idle_in_transaction_session_timeout', '%dms', true)", min(max(idle.Milliseconds(), 1), maxBound))}
	if !withLength {
		return sets
	}
	bound, bounded := timeout, timeout > 0
	if !bounded {
		if housekeeping(ctx) {
			bound, bounded = HousekeepingTimeout, true
		}
		if d, ok := ctx.Deadline(); ok {
			if left := time.Until(d); !bounded || left < bound {
				bound, bounded = left, true
			}
		}
	}
	if !bounded {
		return sets
	}
	ms := bound.Milliseconds() // rounded up below, never by adding to bound: a deadline ~292 years away saturates time.Until at MaxInt64
	if bound%time.Millisecond > 0 {
		ms++
	}
	return append(sets, fmt.Sprintf("set_config('transaction_timeout', '%dms', true)", min(max(ms, 1), maxBound)))
}

// maxBound is the largest value, in milliseconds, of idle_in_transaction_session_timeout and transaction_timeout: an int of PostgreSQL.
const maxBound = math.MaxInt32

// Store keeps the records of the resources it was built with.
type Store struct {
	control    *pgxpool.Pool
	privileged bool
	triggers   bool
	pool       *pgxpool.Pool
	tables     map[string]*table   // by resource name
	unique     map[string][]string // the columns of each unique index or exclusion of every table, by name: a constraint checked at COMMIT is told here

	// ListTimeout is the statement_timeout of every read, asked with the context of the request (a Live setting of the app); nil is DefaultListTimeout.
	ListTimeout func(context.Context) time.Duration

	// IdleTimeout is idle_in_transaction_session_timeout of every transaction of the Store (set local to it); 0 is DefaultIdleInTransaction.
	IdleTimeout time.Duration

	// PathDepth is K, the most steps a path walks, asked with the context of the request (a setting of the app); nil is model.DefaultPathDepth.
	PathDepth func(context.Context) int

	// instance is this Store's id in the registry of the instances (model.OutboxInstancesTable): fresh for each Store, so each process (each
	// App) is its own instance. Beat and Leave write its entry; the claim is fenced by it.
	instance string

	// Keys are the key encryption keys of the app, set once by the start before any request: a write seals every Secret value under the
	// current one, a read opens with the current one and then the previous ones. nil is an app with none: a write that would seal fails
	// (model.ErrNoKEK) and stores nothing.
	Keys *model.Keys

	// RewrapStep, when set (by a test), runs inside Rewrap between the read of a value it seals again and its conditional write: a test writes
	// the record there, as any writer may.
	RewrapStep func(resource, field, id string)
}

// depth is K for the reads of ctx.
func (s *Store) depth(ctx context.Context) int {
	if s.PathDepth == nil {
		return model.DefaultPathDepth
	}
	return s.PathDepth(ctx)
}

// DefaultListTimeout is twice the worst bounded list measured (16 indexed laterals over 200,000 records: 2.29 s).
const DefaultListTimeout = 5 * time.Second

// Config parses a connection URL for a pool that works behind a pooler in transaction mode: the session carries no state, and a request
// whose context ends cancels its statement and keeps the connection, where pgx by default closes it. The deploy rules are in
// docs/operating.md, "Behind a pooler".
func Config(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: c, DeadlineDelay: time.Second}
	}
	return cfg, nil
}

// New returns a Store over pool for rs, whose tables and the extra ones (the outbox, when a handler is registered) must already exist (see migrate.DDL).
// The caller bounds ctx: New asks the catalog once per table and sets no deadline of its own (it had a hidden 5 s, shorter than the 30 s the start
// gives its ping and its schema check, and a loaded database exceeded it: the first query after a DDL has a tail of 0.6 s against a median of 7 ms).
func New(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, extra ...model.Table) (*Store, error) {
	if err := model.ValidateAll(rs); err != nil {
		return nil, err
	}
	s := &Store{pool: pool, tables: map[string]*table{}, unique: map[string][]string{}, instance: model.NewID()}
	if err := s.needTable(ctx, keysTable, "Idempotency-Keys"); err != nil {
		return nil, err
	}
	for _, t := range extra {
		if t.Name == model.TriggerTable.Name {
			s.triggers = true
		}
		if err := s.needTable(ctx, t.Name, "an extra table (the outbox of a handler, the files)"); err != nil {
			return nil, err
		}
	}
	for _, r := range rs {
		if r.Unstored { // no table: only a question asks about it
			continue
		}
		if err := s.needTable(ctx, r.Plural, fmt.Sprintf("resource %q", r.Name)); err != nil {
			return nil, err
		}
		t := &table{s: s, r: r, name: `"` + r.Plural + `"`, cols: map[string]bool{}, unique: map[string][]string{}}
		for _, u := range r.UniqueIndexes() {
			t.unique[u.Name] = u.Columns
			s.unique[u.Name] = u.Columns
		}
		for _, p := range r.Partials {
			if p.Unique {
				t.unique[p.Name] = p.Columns
			}
		}
		t.unique[r.Plural+"_pkey"] = []string{"id"} // a client-chosen id that is taken, even by a deleted record
		var cols, all, marks, sets []string
		generated, asText, sealed := map[string]bool{}, map[string]bool{}, map[string]model.Field{}
		for _, f := range r.Fields {
			generated[f.Name] = f.Generated && f.FoldFrom == ""  // a fold z0 writes, with the record (model.Resource.Values)
			asText[f.Name] = f.Type == model.JSON && !f.Sealed() // read as text: pgx would decode a jsonb into float64s and lose digits
			if f.Sealed() {
				sealed[f.Name] = f
			}
		}
		for i, c := range r.Columns() {
			t.cols[c.Name] = true
			q := `"` + c.Name + `"`
			switch {
			case r.IsFoldColumn(c.Name): // written with its field, never read into a record
			case asText[c.Name]:
				all = append(all, q+"::text")
			default:
				all = append(all, q)
			}
			if f, ok := sealed[c.Name]; ok { // a Secret is never Generated: its column is written
				t.sealed = append(t.sealed, sealedCol{f: f, col: i, arg: len(t.written)})
			}
			if generated[c.Name] { // the database provides it: neither written nor, on a read-back, left out
				continue
			}
			t.written = append(t.written, i)
			cols = append(cols, q)
			marks = append(marks, fmt.Sprintf("$%d", len(cols)))
			if i > 0 { // column 0 is id
				sets = append(sets, fmt.Sprintf("%s = $%d", q, len(cols)))
			}
		}
		t.all = all
		t.sel = "SELECT " + strings.Join(all, ", ") + " FROM " + t.name
		t.cut = slices.Clone(all)
		for _, c := range t.sealed {
			t.cut[c.col] = "NULL::text"
		}
		t.selCut = "SELECT " + strings.Join(t.cut, ", ") + " FROM " + t.name
		t.insertHead = "INSERT INTO " + t.name + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"
		t.insert = t.insertHead + " RETURNING " + strings.Join(all, ", ")
		t.update = "UPDATE " + t.name + " SET " + strings.Join(sets, ", ") + ` WHERE "id" = $1 RETURNING ` + strings.Join(all, ", ")
		s.tables[r.Name] = t
	}
	return s, nil
}

func (s *Store) needTable(ctx context.Context, name, what string) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", `"`+name+`"`).Scan(&exists); err != nil {
		return fmt.Errorf("postgres: looking for the table of %s: %w", what, err)
	}
	if !exists {
		return fmt.Errorf("postgres: the table %q of %s does not exist; run migrate.DDL first", name, what)
	}
	return nil
}

// db is what a pool and a transaction both do.
type db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

// pgTx is the model.Tx of one transaction.
type pgTx struct {
	ctx   context.Context
	s     *Store
	q     db
	write bool

	pending string // the announcement (JSON) of the next write, "" for none (Announce, announced)
}

// Do runs fn in a SERIALIZABLE transaction, again from the start when PostgreSQL
// cannot serialize it (40001, 40P01, while RetryBudget lasts) and once when a
// unique index says no (23505, 23P01), so a writer that lost a race to the same
// value is told so by the second run.
func (s *Store) Do(ctx context.Context, fn func(tx model.Tx) error) error {
	return s.run(ctx, func(tx pgx.Tx) error { return fn(&pgTx{ctx: ctx, s: s, q: tx, write: true}) })
}

// On is the model.Tx of tx, a transaction the caller opened (z0.Serializable): every read of it is a statement of tx, so it sees tx's snapshot and
// takes tx's SIRead locks, and no second connection is taken. It is the transaction of a write (an outbox resource is refused, as in a Do).
func (s *Store) On(ctx context.Context, tx pgx.Tx) model.Tx {
	return &pgTx{ctx: ctx, s: s, q: tx, write: true}
}

// View runs fn in one read-only REPEATABLE READ transaction, so every read of fn sees the same snapshot and a
// write fails in the database as well as in pgTx. It takes no SIREAD locks, so the read-only anomaly of
// SERIALIZABLE writers stays possible; SERIALIZABLE READ ONLY DEFERRABLE would close it at the price of waiting.
// Under [WithSerialRead] it runs SERIALIZABLE READ ONLY instead: PostgreSQL aborts the read or a writer that would
// make the anomaly, and a read it aborts (40001) is model.ErrContention, made again by its caller, never here.
// Each read costs BEGIN, its statement and COMMIT; under [WithSnapshot] the first read begins the one transaction every later read of ctx runs in.
func (s *Store) View(ctx context.Context, fn func(tx model.Tx) error) error {
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	begin := "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY"
	if SerialRead(ctx) {
		opts = pgx.TxOptions{IsoLevel: pgx.Serializable, AccessMode: pgx.ReadOnly}
		begin = "BEGIN ISOLATION LEVEL SERIALIZABLE READ ONLY"
	}
	if s.privileged {
		begin += "; SET LOCAL search_path=pg_catalog"
	}
	timeout := DefaultListTimeout
	if s.ListTimeout != nil {
		timeout = s.ListTimeout(ctx)
	}
	// no JIT (a compile that costs more than a bounded list), a plan for the values of this request (a cached generic plan misjudges a
	// list bound to one actor), and a limit on the statement: a slow list holds a pool connection, so it slows the whole app
	opts.BeginQuery = withActor(ctx, begin, append(limits(ctx, s.IdleTimeout, 0, false),
		"set_config('jit', 'off', true)", "set_config('plan_cache_mode', 'force_custom_plan', true)",
		fmt.Sprintf("set_config('statement_timeout', '%dms', true)", timeout.Milliseconds()))...)
	run := func(tx pgx.Tx) error { return fn(&pgTx{ctx: ctx, s: s, q: tx}) }
	var err error
	h, held := ctx.Value(snapshotKey{}).(*snapshot)
	if held && SerialRead(ctx) { // its answer counts only once its transaction commits, and the end of a snapshot tells no one that it did not
		return errors.New("postgres: a read is asked under postgres.WithSnapshot and postgres.WithSerialRead together: take one")
	}
	if held && h.tx == nil { // the first read under WithSnapshot begins the transaction its end ends
		h.tx, err = s.pool.BeginTx(ctx, opts)
	}
	switch {
	case err != nil:
	case held:
		err = run(h.tx)
	default:
		err = pgx.BeginTxFunc(ctx, s.pool, opts, run)
	}
	pe, ok := errors.AsType[*pgconn.PgError](err)
	switch {
	case ok && pe.Code == "57014" && ctx.Err() == nil: // the timeout above; a client that went away has no context
		return fmt.Errorf("%w: %w", model.ErrTimeout, err)
	case ok && pe.Code == "40001":
		return fmt.Errorf("%w: %w", model.ErrContention, err)
	case ok && pe.Code == idleTimeoutCode: // the idle bound ended the session: the read of a stalled request, as slow as a timeout
		return fmt.Errorf("%w: %w", model.ErrTimeout, err)
	}
	return err
}

type serialReadKey struct{}

// WithSerialRead is ctx whose reads ([Store.View]) run at SERIALIZABLE READ ONLY: the pages of the scan of a date trigger, which a write that
// began before the activation of the flow and commits after a page must not miss. The writes under it are as they are.
// Law: FlowAt.due_attempted
func WithSerialRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, serialReadKey{}, true)
}

// SerialRead says the reads of ctx run at SERIALIZABLE READ ONLY ([WithSerialRead]).
func SerialRead(ctx context.Context) bool { v, _ := ctx.Value(serialReadKey{}).(bool); return v }

type snapshotKey struct{}

// snapshot is the one read-only transaction of the reads of a context under [WithSnapshot], nil until the first read.
type snapshot struct{ tx pgx.Tx }

// WithSnapshot is ctx whose reads ([Store.View]) run in one REPEATABLE READ READ ONLY transaction, begun by the first read and ended by end:
// every page of a list read under it is the answer of one snapshot, so a record whose sort field changes between two pages is neither
// listed twice nor missed (a flow's list: an each's snapshot, a list step). The reads are made one after another, never at once, and not
// under [WithSerialRead], whose answer counts only once its transaction commits (View refuses the two together). The settings the first
// read's BEGIN makes hold for every page: its actor, its request id and its statement timeout. A read that fails leaves the transaction
// aborted, so every later read of ctx fails too.
// Law: FlowEach.snapshot_whole_or_incident
func WithSnapshot(ctx context.Context) (context.Context, func()) {
	h := &snapshot{}
	return context.WithValue(ctx, snapshotKey{}, h), func() {
		if h.tx != nil {
			_ = h.tx.Commit(context.WithoutCancel(ctx)) // read only: what was read stands whatever the commit answers
		}
	}
}

// ReadCommitted runs fn in one READ COMMITTED transaction and hands it the outbox part of a Tx: the claim, the end and the purge of a runner,
// the prune of the registry, and the two statements of an operator on one row (Requeue, Discard). It is Run with RunOptions.ReadCommitted, so the 40P01 retry and the
// outcome-unknown rule are the ones of Do; PostgreSQL gives no 40001 at this level. No other table is read by it: a SERIALIZABLE transaction
// never reads z0_outbox, so the runners never abort a write of the app.
func (s *Store) ReadCommitted(ctx context.Context, fn func(tx model.OutboxTx) error) error {
	return s.runWith(ctx, RunOptions{ReadCommitted: true}, func(tx pgx.Tx) error { return fn(&pgTx{ctx: ctx, s: s, q: tx, write: true}) })
}

// withActor tells the database who acts, for a trigger or a row-level security policy of the user: the setting z0.actor, local to the
// transaction (the third argument true), so it ends at COMMIT or ROLLBACK and is safe behind a pooler in transaction mode. It is context, not
// a security boundary: any session can set it. The setting rides the BEGIN: pgx sends TxOptions.BeginQuery over the simple protocol, so
// BEGIN and set_config are one round trip. A request with no actor and no sets gets the BEGIN as it is. A reader must write
// NULLIF(current_setting('z0.actor', true), ”), because the setting reads ” and not NULL on a connection that held it before.
// sets are more set_config(..., true) calls for the same round trip (a read's own settings).
func withActor(ctx context.Context, begin string, sets ...string) string {
	// the actor, then what an audit trigger reads: the actor's kind and via, the handler whose api writes, the request id; each only when not empty
	a := model.ActorFrom(ctx)
	for _, kv := range [...][2]string{{"z0.actor", a.ID}, {"z0.kind", string(a.Kind)}, {"z0.via", a.Via}, {"z0.handler", model.WrittenBy(ctx)}, {"z0.request_id", model.RequestIDFrom(ctx)}} {
		if kv[1] != "" {
			sets = append(sets, "set_config('"+kv[0]+"', "+quoteLiteral(kv[1])+", true)")
		}
	}
	if len(sets) == 0 {
		return ""
	}
	for i := range sets {
		sets[i] += " IS NULL" // booleans back, not the values: a client_encoding that cannot spell the id would fail the request
	}
	return begin + "; SELECT " + strings.Join(sets, ", ")
}

// quoteLiteral writes s as an SQL expression that is the text s and nothing else: its bytes in hex, which the server turns back into
// text. Any quoting of the text itself depends on client_encoding (in SJIS, GBK and BIG5 a valid UTF-8 id can end in a byte that
// swallows the backslash after it, and the quote that follows closes the string: the rest of the id runs as SQL) and on
// standard_conforming_strings; ASCII hex depends on neither. An id with a NUL byte or invalid UTF-8 is refused by the server.
func quoteLiteral(s string) string {
	return "convert_from(decode('" + hex.EncodeToString([]byte(s)) + "', 'hex'), 'UTF8')"
}

// DoRaw is Do for a module that writes through the engine and with its own SQL in one transaction (z0.Do): fn is given the pgx
// transaction as well as the model.Tx on it, and o is the budget of the retry. Like Do, fn can run many times.
func (s *Store) DoRaw(ctx context.Context, o RunOptions, fn func(raw pgx.Tx, tx model.Tx) error) error {
	return s.runWith(ctx, o, func(tx pgx.Tx) error { return fn(tx, &pgTx{ctx: ctx, s: s, q: tx, write: true}) })
}

// run is Run with the refusals of the app's own rules mapped (refusal): a write of a resource.
func (s *Store) run(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.runWith(ctx, RunOptions{}, fn)
}

func (s *Store) runWith(ctx context.Context, o RunOptions, fn func(tx pgx.Tx) error) error {
	if o.Idle == 0 {
		o.Idle = s.IdleTimeout
	}
	o.control = s.privileged
	err := Run(ctx, s.pool, o, fn)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && s.Protected() {
		if pe.Code == "23505" && pe.TableName == keysTable {
			return model.ErrKeyReused
		}
		if pe.Code == "42501" {
			return fmt.Errorf("database rights do not match the installation. Run check: %w", err)
		}
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok && s.privileged {
		return errors.New("control connection failed")
	}
	if errors.Is(err, model.ErrContention) || errors.Is(err, model.ErrOutcomeUnknown) {
		return err
	}
	if _, ok := errors.AsType[*pgconn.PgError](err); ok {
		return s.refuse(err)
	}
	return err
}

// RunOptions are what a caller of [Run] may change.
type RunOptions struct {
	control bool
	// ReadOnly runs fn as REPEATABLE READ READ ONLY, which cannot abort and waits for nothing: a read of one snapshot that still carries z0.actor.
	ReadOnly bool
	// ReadCommitted runs fn at READ COMMITTED, for a write that reads nothing it decides by: the outbox rows and the registry of the instances
	// (Store.ReadCommitted), the statements of an upload (files.go, filerows.go), a module's by z0.ReadCommittedTx; the retry of a deadlock and
	// the outcome-unknown rule stay.
	ReadCommitted bool
	// Budget is how long a failed serialization is run again; 0 is the budget the context carries ([WithBudget]: the start's), else RetryBudget.
	// The context's deadline cuts it.
	Budget time.Duration
	// Idle is idle_in_transaction_session_timeout of each try (local to its transaction); 0 is DefaultIdleInTransaction.
	Idle time.Duration
	// Timeout is transaction_timeout of each try (local to its transaction); 0 is the time left to the deadline of the context, or
	// HousekeepingTimeout under [WithHousekeeping] when that is shorter, else none. A try that runs past it is ended by the server, and Run
	// answers model.ErrTimeout (with model.ErrContention).
	Timeout time.Duration
}

type budgetKey struct{}

// WithBudget is ctx with a retry budget: every [Run] under it that is given no RunOptions.Budget runs again for d, not RetryBudget. The
// start of an app gives its context one, so that every write the start makes (its own and a module's) has it, and none can forget it.
func WithBudget(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, budgetKey{}, d)
}

// Run is the one retry rule of z0's transactions, for the Store and for a module that writes with its own SQL (z0.Serializable): it runs fn in a
// transaction at SERIALIZABLE (REPEATABLE READ READ ONLY or READ COMMITTED, as o says), again after 40001 or 40P01 with a short random pause while the budget lasts (then model.ErrContention, with
// PostgreSQL's error inside; when the budget ended inside the first try, model.ErrTimeout too), once after 23505 or 23P01 (the second one is returned as PostgreSQL's own error), and never again when the
// answer to COMMIT was lost (model.ErrOutcomeUnknown). Every BEGIN sets z0.actor from the context's actor, and the two bounds of the transaction
// (RunOptions.Idle and RunOptions.Timeout, each try with its own: the time left to the deadline of the request, so the server ends a
// transaction whose client is gone or stalled at the latest when the request would have ended; for the app's own background work ten minutes,
// [WithHousekeeping]). A try the server ends at its timeout (25P04) or at its idle bound (25P03)
// is model.ErrTimeout with model.ErrContention, the answer of a first try that outlasted the budget: the API's 503 timeout; at COMMIT it is
// model.ErrOutcomeUnknown, as any lost answer to it. fn can run many times: it must not
// hash, sleep or call out. An attempt is judged by the latest error PostgreSQL gave that is not 25P02, as seen through Exec, Query and QueryRow, whatever fn did with it: a swallowed 40001 is run again.
func Run(ctx context.Context, pool *pgxpool.Pool, o RunOptions, fn func(tx pgx.Tx) error) error {
	serial, unique := 0, 0
	budget := RetryBudget
	if b, ok := ctx.Value(budgetKey{}).(time.Duration); ok && b > 0 {
		budget = b
	}
	if o.Budget > 0 {
		budget = o.Budget
	}
	deadline := time.Now().Add(budget)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	opts, begin := pgx.TxOptions{IsoLevel: pgx.Serializable}, "BEGIN ISOLATION LEVEL SERIALIZABLE"
	switch {
	case o.ReadOnly:
		opts, begin = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY"
	case o.ReadCommitted:
		opts, begin = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, "BEGIN ISOLATION LEVEL READ COMMITTED"
	}
	// Law: Duties.writable_path
	if o.control {
		begin += "; SET LOCAL search_path=pg_catalog"
	}
	for {
		opts.BeginQuery = withActor(ctx, begin, limits(ctx, o.Idle, o.Timeout, true)...) // each try: the time left to the deadline is shorter
		committing := false                                                              // fn is done: what fails next is COMMIT
		kept := &keepLatest{}
		err := pgx.BeginTxFunc(ctx, pool, opts, func(tx pgx.Tx) error {
			kept.Tx = tx
			if err := fn(kept); err != nil {
				return err
			}
			committing = true
			return nil
		})
		var pe *pgconn.PgError
		isPg := errors.As(err, &pe)
		if err != nil && committing && !o.ReadOnly && !errors.Is(err, pgx.ErrTxCommitRollback) && !pgconn.SafeToRetry(err) && (!isPg || lostConn(pe)) {
			// No answer to COMMIT (the connection dropped, or the request ended), or the server or the pooler said the
			// connection is gone (a FATAL, or class 08): the transaction may be written. Any other answer (a PgError,
			// a COMMIT the server turned into a rollback, or a context that was done before COMMIT was sent) is final. Never run again: that could write twice.
			return fmt.Errorf("%w: %w", model.ErrOutcomeUnknown, err)
		}
		// The attempt is judged by PostgreSQL's error, not by what fn did with it: a swallowed 40001 or 40P01 is retried, and a
		// causeless answer (25P02, a COMMIT that became a rollback) is replaced by its cause. fn's own error stays otherwise.
		if first := kept.last.Load(); err != nil && first != nil && (isPg && pe.Code == "25P02" || !isPg && (first.Code == "40001" || first.Code == "40P01" || errors.Is(err, pgx.ErrTxCommitRollback))) {
			err, pe, isPg = first, first, true
		}
		if !isPg {
			return err
		}
		switch pe.Code {
		case txTimeoutCode, idleTimeoutCode: // the server ended the session at a bound of this transaction: nothing of it is written (a COMMIT it ended is above)
			return fmt.Errorf("%w: %w: %w", model.ErrTimeout, model.ErrContention, err)
		case "40001", "40P01":
			// a short random pause, longer each time, so the writers that clashed do not clash again at once
			serial++
			pause := time.Duration(rand.IntN(1<<min(serial, 6))+1) * time.Millisecond // #nosec G404 -- retry jitter, not a secret
			if time.Now().Add(pause).Before(deadline) {
				slog.DebugContext(ctx, "postgres: the transaction could not be serialized; run again", "code", pe.Code, "try", serial)
				select {
				case <-time.After(pause):
					continue
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			// the expected outcome of contention is Debug per retry; the budget spent is one Warn, the caller's answer (409 or 503) says the rest
			slog.WarnContext(ctx, "postgres: the retry budget is spent", "code", pe.Code, "tries", serial)
			if serial == 1 { // the budget ended inside the first try: it was too slow, not too contended
				return fmt.Errorf("%w: %w: %w", model.ErrTimeout, model.ErrContention, err)
			}
			return fmt.Errorf("%w: %w", model.ErrContention, err)
		case "23505", "23P01":
			if unique++; unique < 2 {
				continue
			}
		}
		return err
	}
}

// keepLatest is the transaction fn sees. It keeps the latest PgError that is not 25P02 (atomic: a Hook's goroutines reach the transaction):
// with no savepoint that is the first error, with one it is the error that aborted the attempt. Run judges the attempt by it.
// ponytail: Exec, Query, QueryRow, SendBatch and their rows watch; Begin, CopyFrom and Prepare do not (no caller); add them when one appears.
type keepLatest struct {
	pgx.Tx
	last atomic.Pointer[pgconn.PgError]
}

// HoldsAQuestion asks the database, in tx, whether a read in it may decide what it is asked for: a SERIALIZABLE transaction (a write's), or a
// REPEATABLE READ READ ONLY one (a read's one snapshot). Any other (READ COMMITTED, where each statement sees another snapshot and a writer
// that takes an allowance away commits beside the read unseen; REPEATABLE READ that writes, the write skew) is false, whoever began it: [Run],
// a savepoint inside one (which runs at its top transaction's level), an app's own pgx transaction or a wrapper around one.
// One statement, no lock. The error is the database's.
func HoldsAQuestion(ctx context.Context, tx pgx.Tx) (bool, error) {
	var level, readOnly string
	if err := tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')`).Scan(&level, &readOnly); err != nil {
		return false, err
	}
	return level == "serializable" || level == "repeatable read" && readOnly == "on", nil
}

func (k *keepLatest) note(err error) error {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code != "25P02" {
		k.last.Store(pe)
	}
	return err
}

func (k *keepLatest) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := k.Tx.Exec(ctx, sql, args...)
	return tag, k.note(err)
}

func (k *keepLatest) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := k.Tx.Query(ctx, sql, args...)
	if err != nil {
		return rows, k.note(err)
	}
	return keptRows{rows, k}, nil
}

func (k *keepLatest) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return keptRow{k.Tx.QueryRow(ctx, sql, args...), k}
}

func (k *keepLatest) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	return keptBatch{k.Tx.SendBatch(ctx, b), k}
}

// keptBatch watches the results of a batch as keepLatest watches a statement: each result, and the close, is noted.
type keptBatch struct {
	pgx.BatchResults
	k *keepLatest
}

func (b keptBatch) Exec() (pgconn.CommandTag, error) {
	tag, err := b.BatchResults.Exec()
	return tag, b.k.note(err)
}

func (b keptBatch) Query() (pgx.Rows, error) {
	rows, err := b.BatchResults.Query()
	if err != nil {
		return rows, b.k.note(err)
	}
	return keptRows{rows, b.k}, nil
}

func (b keptBatch) QueryRow() pgx.Row { return keptRow{b.BatchResults.QueryRow(), b.k} }

func (b keptBatch) Close() error { return b.k.note(b.BatchResults.Close()) }

type keptRows struct {
	pgx.Rows
	k *keepLatest
}

func (r keptRows) Next() bool {
	if r.Rows.Next() {
		return true
	}
	_ = r.k.note(r.Err())
	return false
}

func (r keptRows) Close() {
	r.Rows.Close()
	_ = r.k.note(r.Err())
}

type keptRow struct {
	pgx.Row
	k *keepLatest
}

func (r keptRow) Scan(dest ...any) error { return r.k.note(r.Row.Scan(dest...)) }

// lostConn is an error that says the connection died, not that the statement failed:
// a backend that was killed (57P01), a pooler's "server conn crashed?" (08P01).
func lostConn(pe *pgconn.PgError) bool {
	return pe.Severity == "FATAL" || pe.SeverityUnlocalized == "FATAL" || strings.HasPrefix(pe.Code, "08")
}
