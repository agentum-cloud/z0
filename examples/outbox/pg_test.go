package outbox_test

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/outbox"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

var schemas = []z0.Interface{outbox.Task{}}

// rules is what the owner of these tests puts in force: a task is its creator's, and a row is for the handler's actor.
//
//go:embed testdata/rules.json
var rules []byte

// start is the app on the database of the test, which ann, an owner, has opened.
func start(t *testing.T, opts ...z0.Option) *z0.App {
	t.Helper()
	app, err := z0.New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ann := func(r *http.Request) *http.Request { // a bearer token where the app has a login
		return ownertest.Bearer("ann")(r.WithContext(z0.WithActor(r.Context(), "ann")))
	}
	if err := ownertest.PutInForce(app, ann, rules); err != nil {
		t.Fatal(err)
	}
	return app
}

// TestMain lets the test binary print the DDL of the app: the database of a test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("OUTBOX_DDL") != "" {
		var fx outbox.Effects                                                                                        // the table of the outbox exists only for an app that has a handler
		z0.Run(schemas, withHandler(z0.Handler{Name: "task_handler", Func: fx.Handle, Resources: []string{"task"}})) // exits
	}
	os.Exit(m.Run())
}

var errNoPostgres = errors.New("no PostgreSQL")

// create makes a database of its own on the PostgreSQL of Z0_TEST_PG with the tables of the app, and
// points DATABASE_URL at it. drop removes it.
func create() (drop func(), err error) {
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("%w at %s: %v", errNoPostgres, dsn, err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return nil, err
	}
	drop = func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return drop, err
	}
	u.Path = "/" + name
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "OUTBOX_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		return drop, fmt.Errorf("ddl: %w", err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return drop, err
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		return drop, fmt.Errorf("apply the ddl: %w", err)
	}
	_ = os.Setenv("DATABASE_URL", u.String())
	return drop, nil
}

// database is create for a test: dropped with it, skipped when no PostgreSQL answers.
func database(t *testing.T) {
	t.Helper()
	drop, err := create()
	if errors.Is(err, errNoPostgres) {
		t.Fatalf("no PostgreSQL: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
}
