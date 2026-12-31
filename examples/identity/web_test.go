// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// webRules is the rows the browser tests need beside the example's and the modules': a note opens, and is made, after a sign-in of the last ten minutes only, the list
// of a person's consents after one with a second factor, and every person may do to an account and to a stopped run what an administrator does.
func webRules(integrator string, but ...string) []byte {
	// the allow row beside each: a read is answered with the challenge when the request alone decides it, not a field of the record
	var out []string
	for resource, rows := range map[string]string{
		// Exercise pending and active with one test key. Renaming it changes the
		// decision and the version so an earlier confirmation must be rejected.
		"api_key": `[{"key":"wait-for-rename","when":{"all":[{"field":"$request.action","eq":"activate"},{"field":"$old.name","eq":"Waiting for review"}]},"then":{"effect":"deny"}}]`,
		// The test integrator can inspect clients and register public assistants.
		// This fixture adds no right to edit them.
		"oauth_client": `[{"key":"integration-read","when":{"all":[{"field":"$actor.id","eq":"` + integrator + `"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}},
			{"key":"integration-create","when":{"all":[{"field":"$actor.id","eq":"` + integrator + `"},{"field":"$request.kind","eq":"person"},{"field":"$request.token","eq":"session"},{"field":"$request.action","eq":"create"},{"field":"trusted","eq":false},{"field":"kind_ceiling","eq":"agent"},{"field":"pkce_required","eq":true}]},"then":{"effect":"allow"}}]`,
		"note": `[{"key":"recent-sign-in","when":{"all":[{"field":"$request.action","in":["get","create"]},{"field":"$request.auth_age","gt":600}]},"then":{"effect":"deny"}},
			{"key":"persons-open","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}]`,
		"oauth_grant": `[{"key":"second-factor","when":{"all":[{"field":"$request.action","eq":"list"},{"field":"$request.amr","lacks":"mfa"}]},"then":{"effect":"deny"}},
			{"key":"persons-list","when":{"all":[{"field":"$request.action","eq":"list"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}]`,
		"user": `[{"key":"persons-read-accounts","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},
			{"key":"persons-run-accounts","when":{"all":[{"field":"$request.action","in":["disable","end_sessions","reset_factors"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},
			{"key":"persons-enable-accounts","when":{"all":[{"field":"$request.action","eq":"enable"},{"field":"$old.disabled_at","ne":null},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}]`,
		// core has a table of its own for the runs of the flows
		"flow_run": `[{"key":"persons-run-flows","when":{"all":[
			{"field":"$request.action","in":["get","list","retry","compensate","terminate","settle","patch"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}]`,
	} {
		if slices.Contains(but, resource) {
			continue
		}
		replaces := ""
		switch resource { // every person does here what an owner may, so the row of the owners covers nothing more
		case "flow_run":
			replaces = `"replaces":["owners-mend-a-stopped-run"],`
		case "user":
			replaces = `"replaces":["owners-offboard"],`
		}
		out = append(out, `{"name":"test-`+resource+`","resource":"`+resource+`","extend":true,`+replaces+`"table":{"rows":`+rows+`}}`)
	}
	return []byte("[" + strings.Join(out, ",") + "]")
}

// webApp serves this app as main wires it over TLS on https://localhost, on a database of its own, with one route of the tests', and gives its address. With moved
// the address of the app is another, https://lanshop.test, and its passkeys are of the one it had before, https://lan-shop.test.
func webApp(t *testing.T, moved bool, but ...string) string {
	t.Helper()
	pool := migrated(t)
	srv := httptest.NewUnstartedServer(nil)
	served := "https://localhost" + srv.Listener.Addr().String()[strings.LastIndex(srv.Listener.Addr().String(), ":"):]
	base := served
	id, err := users(base, "notes")
	if moved {
		base = "https://lanshop.test"
		id, err = identity.New(t.Context(), nil, identity.Config{Prefix: "/auth", Resource: base, Issuer: base}, identity.WithAppName(appName),
			identity.WithPasskeys("lan-shop.test", base, "https://lan-shop.test"))
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(id.Close)
	pages, err := screens(id)
	if err != nil {
		t.Fatal(err)
	}
	var sent sync.Map // "<address> <purpose>": the code of the newest mail, or the link of an invitation
	text := id.MailText("notes")
	_, mailPlugin := mail.New(func(ctx context.Context, m mail.Message) error {
		about := m.Code
		if m.Purpose == identity.PurposeInvite { // the link, as it stands in the mail
			words, err := text(ctx, m)
			if err != nil {
				return err
			}
			about = regexp.MustCompile(`https://\S+`).FindString(words.Body)
		}
		sent.Store(m.To+" "+m.Purpose, about)
		return nil
	})
	app, err := z0.New(types, id.Plugin(), pages, mailPlugin, people(t, pool, &sent), z0.WithPool(pool), z0.WithAuth(base, id.Verify, id.Issuer()),
		z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	var developer string
	if err := pool.QueryRow(t.Context(), `WITH d AS (
	 INSERT INTO users (id, version, created_at, updated_at, email, email_verified_at, person)
	 VALUES (gen_random_uuid(),1,now(),now(),'integrator@example.com',now(),true) RETURNING id)
	 INSERT INTO password (user_id,hash,changed_at) SELECT id,$1,now() FROM d RETURNING user_id::text`, userHash).Scan(&developer); err != nil {
		t.Fatal(err)
	}
	ownerPuts(t, app, pool, rules, webRules(developer, but...))
	// the client that people join through, and applications that ask for more than who the person is, for the page of the consent: all are the deploy's own,
	// which no request makes
	if _, err := pool.Exec(t.Context(), `INSERT INTO oauth_clients (id, version, created_at, updated_at, client_id, source, name, redirect_uris, allowed_scopes, kind_ceiling, signup_mode,
			token_endpoint_auth_method, pkce_required, trusted)
		SELECT gen_random_uuid(), 1, now(), now(), c.id, 'static', c.name, '["http://localhost:3000/callback"]', c.scopes, c.kind, c.mode, 'none', true, false FROM (VALUES
			('notes', 'Notes', 'openid', 'person', 'open'),
			('ai', 'An AI on this device', 'decisions:list decisions:read decisions:create decisions:evaluate decision_versions:list decision_versions:read decision_versions:create flows:list flows:read flows:create flow_versions:list flow_versions:read flow_versions:create offline_access', 'agent', 'closed'),
			('assistant', 'Notes assistant', 'openid notes:list notes:read notes:create notes:patch sessions:list', 'agent', 'invitation_only')) AS c (id, name, scopes, kind, mode)`); err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = app
	if moved { // as behind a proxy that does not forward the names; else they are in Z0_ALLOWED_HOSTS
		srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Host = "localhost"
			app.ServeHTTP(w, r)
		})
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	// every browser of the tests has one address, which the throttle of the sign-in counts
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for tick := time.NewTicker(200 * time.Millisecond); ; {
			select {
			case <-ctx.Done():
				tick.Stop()
				return
			case <-tick.C:
				_, _ = pool.Exec(ctx, `DELETE FROM attempt`)
			}
		}
	}()
	t.Cleanup(func() { stop(); <-done })
	return served
}

// people is a plugin of the tests alone. POST /test/person makes a person with a verified address, the password of these tests and one note, and answers
// their id; POST /test/passkey gives the person ?id= a passkey of the name ?name= that no browser holds; POST /test/older makes the sign-ins of the person ?id= eleven minutes old; POST /test/run makes a run of
// a flow that a rule has stopped, started by them, and answers its id. POST /test/mail answers what the newest mail to ?to= for ?purpose= is about, its
// code or the link of an invitation, and 404 while there is none; POST /test/end ends the time of the invitation of ?email=. Whoever asks is answered:
// it is never an application's.
func people(t *testing.T, pool *pgxpool.Pool, sent *sync.Map) z0.Option {
	t.Helper()
	answer := func(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context) (string, error)) {
		out, err := fn(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, out)
	}
	person := func(w http.ResponseWriter, r *http.Request) {
		answer(w, r, func(ctx context.Context) (id string, err error) {
			email := r.URL.Query().Get("email")
			err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				if e := tx.QueryRow(ctx, `INSERT INTO users (id, version, created_at, updated_at, email, email_verified_at, person)
					VALUES (gen_random_uuid(), 1, now(), now(), $1, now(), true) RETURNING id::text`, email).Scan(&id); e != nil {
					return e
				}
				if _, e := tx.Exec(ctx, `INSERT INTO password (user_id, hash, changed_at) VALUES ($1, $2, now())`, id, userHash); e != nil {
					return e
				}
				_, e := tx.Exec(ctx, `INSERT INTO notes (id, version, created_at, updated_at, created_by, updated_by, text)
					VALUES (gen_random_uuid(), 1, now(), now(), $1, $1, 'Ask Lan about the lease of the new shop')`, id)
				return e
			})
			return id, err
		})
	}
	older := func(w http.ResponseWriter, r *http.Request) {
		answer(w, r, func(ctx context.Context) (string, error) {
			_, err := pool.Exec(ctx, `UPDATE token SET auth_time = now() - interval '11 minutes' WHERE actor_id = $1`, r.URL.Query().Get("id"))
			return "older", err
		})
	}
	passkey := func(w http.ResponseWriter, r *http.Request) {
		answer(w, r, func(ctx context.Context) (id string, err error) {
			err = pool.QueryRow(ctx, `INSERT INTO passkeys (id, version, created_at, updated_at, registered_at, name, user_id) VALUES (gen_random_uuid(), 1, now(), now(), now(), $2, $1) RETURNING id::text`,
				r.URL.Query().Get("id"), r.URL.Query().Get("name")).Scan(&id)
			return id, err
		})
	}
	run := func(w http.ResponseWriter, r *http.Request) {
		answer(w, r, func(ctx context.Context) (id string, err error) {
			err = pool.QueryRow(ctx, `INSERT INTO flow_runs (id, version, created_at, updated_at, started_by, one_run_per_record, status, node, incident_code, try, planned, compensation_started)
				VALUES (gen_random_uuid(), 1, now(), now(), $1, false, 'incident', 'expire', 'not_allowed', 1, false, false) RETURNING id::text`, r.URL.Query().Get("id")).Scan(&id)
			return id, err
		})
	}
	mailed := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		about, ok := sent.Load(q.Get("to") + " " + q.Get("purpose"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, about)
	}
	end := func(w http.ResponseWriter, r *http.Request) {
		answer(w, r, func(ctx context.Context) (string, error) {
			_, err := pool.Exec(ctx, `UPDATE invitations SET expires_at = now() - interval '1 minute' WHERE email = $1`, r.URL.Query().Get("email"))
			return "over", err
		})
	}
	_, o := z0.WithPlugin(z0.Plugin{Name: "test_people", Routes: []z0.Route{
		{Method: http.MethodPost, Path: "/test/mail", ID: "test_mail", Public: true, Handler: http.HandlerFunc(mailed)},
		{Method: http.MethodPost, Path: "/test/end", ID: "test_end", Public: true, Handler: http.HandlerFunc(end)},
		{Method: http.MethodPost, Path: "/test/run", ID: "test_run", Public: true, Handler: http.HandlerFunc(run)},
		{Method: http.MethodPost, Path: "/test/passkey", ID: "test_passkey", Public: true, Handler: http.HandlerFunc(passkey)},
		{Method: http.MethodPost, Path: "/test/person", ID: "test_person", Public: true, Handler: http.HandlerFunc(person)},
		{Method: http.MethodPost, Path: "/test/older", ID: "test_older", Public: true, Handler: http.HandlerFunc(older)},
	}})
	return o
}

// TestTheSignInInABrowser signs people in at this app with a browser (contrib/ui/web/e2e/sign-in.spec.ts, Playwright): `bin/check --web-e2e` sets
// Z0_WEB_E2E, and any other run of this package skips it. A run is of one browser: Chromium, or WebKit with Z0_WEB_BROWSER=webkit. Z0_UI_PICTURES=<folder> takes the pictures of the pages into that folder instead, and
// Z0_WEB_FIREFOX=1 signs in with Firefox, which the gate does not run.
func TestTheSignInInABrowser(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	project := []string{"--project=sign-in"}
	switch {
	case os.Getenv("Z0_WEB_BROWSER") == "webkit":
		project = []string{"--project=sign-in-webkit"}
	case os.Getenv("Z0_UI_PICTURES") != "":
		project = []string{"--project=sign-in-pictures"}
	case os.Getenv("Z0_WEB_FIREFOX") != "":
		project = []string{"--project=sign-in-firefox"}
	}
	inBrowser(t, webApp(t, false), project...)
}

// inBrowser runs the browser tests of a project against the app at the address.
func inBrowser(t *testing.T, address string, project ...string) {
	t.Helper()
	args := append([]string{"exec", "playwright", "test"}, project...)
	if only := os.Getenv("Z0_WEB_E2E"); only != "1" { // a part of the title of the tests to run, for the one who writes them
		args = append(args, "--grep", only)
	}
	cmd := exec.CommandContext(t.Context(), "pnpm", args...)
	cmd.Dir = "../../contrib/ui/web" // the browser tests of the web package
	cmd.Env = append(os.Environ(), "Z0_E2E_URL="+address)
	// the tests of the sign-in ask for a second factor before anybody lists a consent, and count on none: those of the account have an application
	// of their own, with the rows of the module for them
	if project[0] == "--project=sign-in" || project[0] == "--project=sign-in-webkit" || project[0] == "--project=sign-in-firefox" {
		cmd.Env = append(cmd.Env, "Z0_ACCOUNT_URL="+webApp(t, false, "oauth_grant"))
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the browser tests: %v", err)
	}
}

// TestThePasskeysAfterAMoveInABrowser is what a browser does of an app that moved to another address and named it (identity.WithPasskeys): it reads the file of
// the old address and lets the new one use its passkeys (contrib/ui/web/e2e/moved.spec.ts). In Chromium alone, which is told where names that no DNS has are.
func TestThePasskeysAfterAMoveInABrowser(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_WEB_E2E") == "" {
		t.Skip("the browser tests run under bin/check --web-e2e")
	}
	inBrowser(t, webApp(t, true), "--project=moved")
}
