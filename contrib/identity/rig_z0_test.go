// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// The one rig. Every test app of this package is built here: the module over a database of its own (testdata/schema.sql and the migrations), the
// resources of the module and the test's Note, and the rig's rows (identity.RigSeed: testdata/tables.json for the resources the module
// declares, and the module's own seed of session, invitation and login_identity, which its plugin brings). A test whose subject needs a table
// narrower or wider than the rig's puts it in force through the API of the app (narrow, setTable) over this rig; none seeds a table by hand.

// notesDDL is the table of Note, the test's own resource.
const notesDDL = `CREATE TABLE notes (id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
	created_by text, created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text, name text NOT NULL)`

// settingRowsDDL is the table of SettingRow, the resource that holds the stored settings.
const settingRowsDDL = `CREATE TABLE setting_rows (id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
	created_by text, created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text, key text NOT NULL, value text NOT NULL, status text NOT NULL);
	CREATE UNIQUE INDEX setting_rows_key_key ON setting_rows (key) WHERE deleted_at IS NULL`

// rigSpec is what a test chooses of the rig. The zero value is the module with no provider, the mail plugin off, and the module's declared scopes.
type rigSpec struct {
	tune func(*pgxpool.Config)
	tr   pgx.QueryTracer // the statements of the pool, seen by a tracer (nil: none)
	edit func(*identity.Config)
	send mail.Transport // the mail plugin's Transport (nil: no mail plugin)
	app  []z0.Option    // options of the app besides the module's, the rows and the mail
	opts []identity.Option
	// stored makes the app read its settings from the table setting_rows (SettingRow): the values given are rows of it before the module starts.
	stored map[string]string
	bare   bool // no WithScopes: the module takes the scopes of the app
	// module is called on the module before the app is built on it (a switch only the module has: SetRegistration).
	module func(*identity.Identity)
	// resources changes the resources of the app from the module's own (an app that declares one of them itself).
	resources func([]z0.Interface) []z0.Interface
	schemas   []z0.Interface // resources of the test besides Note
	ddl       string         // statements of the database's template, after the module's (the tables of schemas)
	lag       string         // the database's clock lags the host's by this interval (identity.HostAhead; the test calls pgtest.Own)
}

// The rig runs on the rig's rows: every table in force after its start is the rig's of its resource (testdata/tables.json), the
// module's own seed (session, invitation, login_identity), or, the mail plugin listed, the table of mail (testdata/mail.json), row for row; a rig
// row that differs from the rig's seed fails here. The rows wanted are read from the bytes of the three sources, not through the functions the
// rig derives its seed with, so a fault of the derivation fails too.
func TestTheRigRunsOnItsTables(t *testing.T) {
	t.Parallel()
	send := func(context.Context, mail.Message) error { return nil }
	r := buildRig(t, rigSpec{edit: func(c *identity.Config) { c.Issuer = "http://localhost" }, send: send})
	declared := map[string]bool{"mail": true} // the mail plugin's resource
	for _, x := range r.m.Resources() {
		declared[z0.ResourceName(x)] = true
	}
	file := func(name string) []byte {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	want := map[string]json.RawMessage{}
	for _, src := range [][]byte{file("testdata/tables.json"), identity.IdentitySeed(), file("testdata/mail.json")} {
		var part []struct {
			Resource string
			Table    json.RawMessage
		}
		if err := json.Unmarshal(src, &part); err != nil {
			t.Fatal(err)
		}
		for _, e := range part {
			if e.Table != nil && declared[e.Resource] {
				want[e.Resource] = e.Table
			}
		}
	}
	if len(want) < 11 { // tables.json's seven, the module's three and mail
		t.Fatalf("the rig's seed has %d tables: %v", len(want), want)
	}
	rows := func(table []byte) (out []any) {
		var x struct{ Rows []any }
		if err := json.Unmarshal(table, &x); err != nil {
			t.Fatal(err)
		}
		return x.Rows
	}
	flows := map[string]string{} // a row's {"flow": name} is stored bound to the flow's id
	fr, err := r.pool.Query(context.Background(), `SELECT id::text, name FROM flows`)
	if err != nil {
		t.Fatal(err)
	}
	for fr.Next() {
		var id, name string
		if err := fr.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		flows[id] = name
	}
	for res, table := range want {
		var got []byte
		if err := r.pool.QueryRow(context.Background(), `SELECT v."table" FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id WHERE d.resource = $1`, res).Scan(&got); err != nil {
			t.Fatalf("the table in force of %s: %v", res, err)
		}
		for id, name := range flows {
			got = bytes.ReplaceAll(got, []byte(`"`+id+`"`), []byte(`{"flow": "`+name+`"}`))
		}
		if g, w := rows(got), rows(table); !reflect.DeepEqual(g, w) {
			t.Errorf("the rows in force of %s differ from the rig's seed:\n got %v\nwant %v", res, g, w)
		}
	}
}

// rigScopes are the scopes the rig's module declares.
var rigScopes = []string{"notes:read", "notes:list", "notes:write", "notes:create", "users:read", "api_keys:read", "api_keys:list", "api_keys:update", "api_keys:patch", "api_keys:delete"}

func buildRig(t *testing.T, sp rigSpec) *tokRig {
	t.Helper()
	ctx := context.Background()
	schemas, app := append([]z0.Interface{Note{}}, sp.schemas...), sp.app
	ddl := notesDDL
	if sp.ddl != "" {
		ddl += ";" + sp.ddl
	}
	if sp.stored != nil {
		ddl += ";" + settingRowsDDL
		schemas = append(schemas, SettingRow{})
		app = append([]z0.Option{withSettingsResource("setting_rows")}, app...)
	}
	var pool, control *pgxpool.Pool
	var pools z0.Option
	if platformtest.Protected() {
		schema, err := os.ReadFile("testdata/schema.sql")
		if err != nil {
			t.Fatal(err)
		}
		b, c := platformtest.Split(t, string(schema)+";"+ddl, func(cfg *pgxpool.Config) {
			cfg.MaxConns = 12
			cfg.ConnConfig.Tracer = sp.tr
			if sp.tune != nil {
				sp.tune(cfg)
			}
		})
		pool, control, pools = b, c, z0.WithPools(b, c)
	} else {
		pool = identity.NewDBWith(t, sp.tr, sp.tune, ddl)
	} // the tables of the rig are in the template of the list
	if sp.lag != "" {
		pool = identity.HostAhead(t, pool, sp.lag)
		pools = platformtest.Pools(pool)
	}
	for k, v := range sp.stored {
		if _, err := pool.Exec(ctx, `INSERT INTO setting_rows (id, version, created_at, updated_at, key, value, status) VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'active')`, k, v); err != nil {
			t.Fatal(err)
		}
	}
	cfg := identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true}
	if sp.edit != nil {
		sp.edit(&cfg)
	}
	if cfg.Issuer != "" {
		cfg.SignupOpen = false // with the provider the mode of a client decides who signs up: the global switch is refused
	}
	opts := sp.opts
	if !sp.bare {
		opts = append([]identity.Option{identity.WithScopes(rigScopes...)}, opts...)
	}
	m, err := identity.New(ctx, pool, cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, m.Close)
	if sp.module != nil {
		sp.module(m)
	}
	r := &tokRig{pool: pool, control: control, m: m}
	if cfg.Issuer != "" {
		addModeClient(t, pool, rigClientID, "open")
		r.signupClient = rigClientID
	}
	verify := func(ctx context.Context, tok string) (z0.Principal, error) {
		p, err := m.Verify(ctx, tok)
		if f, ok := r.foreign.Load().(z0.Verifier); ok && errors.Is(err, z0.ErrInvalidToken) {
			p, err = f(ctx, tok)
		}
		if k, ok := r.kind.Load().(z0.Kind); ok {
			p.Kind = k
		}
		if f, ok := r.edit.Load().(func(z0.Principal) z0.Principal); ok && err == nil {
			p = f(p)
		}
		if h, _ := r.hook.Load().(func()); err == nil && h != nil {
			h()
		}
		return p, err
	}
	if pools == nil {
		pools = z0.WithPool(pool)
	}
	all := append([]z0.Option{m.Plugin(), pools, z0.WithAuth(cfg.Resource, withOwnerAt(verify, cfg.Resource), m.Issuer()), platformtest.Fixture([]byte(identity.RigSeed(m, nil, noteTable)))}, app...)
	all = append(all, mailOptions(sp.send)...)
	resources := m.Resources()
	if sp.resources != nil {
		resources = sp.resources(resources)
	}
	a, err := identity.NewApp(append(resources, schemas...), all...)
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, a.Close)
	r.app = a
	if cfg.Issuer != "" { // the start makes the first key of each algorithm active; one left next waits on a clock that is not the database's
		if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status <> 'active'`); n != 0 || r.count(t, `SELECT count(*) FROM signing_keys`) == 0 {
			t.Fatalf("the start of the rig left %d signing keys not active: the first key's not_before is not the database's clock", n)
		}
	}
	r.srv = httptest.NewServer(a)
	identity.AtEnd(t, r.srv.Close)
	return r
}

// A name is free to change while a run still belongs to the original flow.
// Law: FirstRules.resolves
//
//testhygiene:serial sets the process environment to select the protected rig
func TestPlatformFlowNameIsNotOwnership(t *testing.T) {
	t.Setenv("Z0_TEST_PROTECTED", "1") //testhygiene:ok the test exercises the protected installation
	r := newInviteRig(t, true)
	id, token := r.invite(t, "pending@example.com")
	ctx := t.Context()
	var flow string
	if err := r.pool.QueryRow(ctx, `SELECT flow_id::text FROM public.z0_platform_flows WHERE slot='identity_invitation'`).Scan(&flow); err != nil {
		t.Fatal(err)
	}
	if _, err := r.control.Exec(ctx, `BEGIN; SET LOCAL search_path=pg_catalog;
 UPDATE "public"."flows" SET name='renamed' WHERE name='identity_invitation';
 INSERT INTO "public"."flows"(id,version,created_at,updated_at,name) VALUES(gen_random_uuid(),1,now(),now(),'identity_invitation'); COMMIT`); err != nil {
		t.Fatal(err)
	}
	d := deployRig{tokRig: r.tokRig, mails: r.mails}
	for range 2 {
		r.srv.Close()
		r.app.Close()
		next, err := d.launch(t)
		if err != nil {
			t.Fatal(err)
		}
		r.tokRig = next
		if state, hashed := r.state(t, id); state != "pending" || !hashed {
			t.Fatal("lost pending invitation")
		}
		var kept bool
		if err = r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM z0_platform_flows b JOIN flows f ON f.id=b.flow_id WHERE b.slot='identity_invitation' AND f.name='renamed' AND f.id=$1) AND NOT EXISTS(SELECT FROM flow_versions v JOIN flows f ON f.id=v.flow_id WHERE f.name='identity_invitation')`, flow).Scan(&kept); err != nil || !kept {
			t.Fatal("platform slot followed the name", err)
		}
	}
	if code, _, _ := r.accept(token); code != 204 {
		t.Fatalf("accept after restart: %d", code)
	}
}
