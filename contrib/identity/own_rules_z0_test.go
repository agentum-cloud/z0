// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// The rows of these tests. ownRows are what an app seeds so that a user reads their own record, reads and lists their own keys, renames or
// deletes one of them (core holds a key to api_keys:update and api_keys:delete), and a person's access token makes a key directly.
const (
	allowAllRow = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	ownUserRow  = `{"key":"own-user","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	ownKeyReads = `{"key":"own-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	// ownKeyWrites are two rows: a login (a direct person, which carries no scope names) and a token that holds api_keys:update or api_keys:delete (core's check)
	ownKeyWrites = `{"key":"own-writes-login","when":{"all":[{"field":"$request.action","in":["update","patch","delete"]},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},` +
		`{"field":"$request.kind","eq":"person"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` +
		`{"key":"own-writes","when":{"all":[{"field":"$request.action","in":["update","patch","delete"]},` +
		`{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	personMints = `{"key":"person-mints","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},` +
		`{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"field":"$request.token","eq":"access"}]},"then":{"effect":"allow"}}`
	// personActivates lets a person activate their own pending key (a person's create is judged as the activate too, so without it every
	// key a person makes stays pending and shows no value)
	personActivates = `{"key":"person-activates","when":{"all":[{"field":"$request.action","eq":"activate"},{"field":"$request.kind","eq":"person"},` +
		`{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"field":"$request.token","eq":"access"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
)

// noteRows are the rows of Note: notes:read reads, notes:write writes; a note named approve-* only a person makes (the app's own "only a
// person approves"), and one named open-* anyone makes (the scopes are then z0's own check, Principal.CheckScopes, alone).
var noteRows = []string{
	`{"key":"approve-person-only","when":{"all":[{"field":"name","in":["approve-login","approve-login2","approve-agent","approve-svc","approve-old","approve-again"]},` +
		`{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}}`,
	`{"key":"open","when":{"field":"name","in":["open-login","open-a","open-b","open-c","open-d"]},"then":{"effect":"allow"}}`,
	`{"key":"notes-read","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.scopes","has":"notes:read"}]},"then":{"effect":"allow"}}`,
	`{"key":"notes-write","when":{"all":[{"field":"$request.action","not_in":["get","list"]},{"field":"$request.scopes","has":"notes:write"}]},"then":{"effect":"allow"}}`,
	// a person's own login carries no scope names and is not checked: the rows admit it as a direct person
	`{"key":"notes-login","when":{"all":[{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`,
}

// rowsTable is a permission table: the first allow or deny by priority (deny first), deny by default.
func rowsTable(inputs string, rows ...string) string {
	return `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"inputs":[` + inputs +
		`],"rows":[` + strings.Join(rows, ",") + `]}`
}

// tableOf is the seed entry of the table of res.
func tableOf(res, inputs string, rows ...string) string {
	return `{"name":"` + res + `","resource":"` + res + `","table":` + rowsTable(inputs, rows...) + `}`
}

// seedOf seeds tables; an app made by newOwnedRig is owned by ownerID, and the schemas declare the scopes the rows test.
func seedOf(tables ...string) []z0.Option {
	return []z0.Option{z0.WithSeed([]byte("[" + strings.Join(tables, ",") + "]"))}
}

// moduleWritesUser is the row the app writes for the module's create of a user (docs/identity.md "The rows the module needs"): a sign-up,
// CreateUser, AddUser. The actions proof, change and factor are the module's own confirmed facts (z0.Handler.Confirms): they need no row. All
// four are the module's alone (z0.Handler.Only). The start refuses to run without this row.
const moduleWritesUser = `{"key":"identity-writes-user","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`

// moduleEndsOthers is the row that admits the module's overrides on the caller's own record ($request.handler = identity): end_other_sessions,
// change_password, change_email, enrol_factor and regenerate_recovery, the app owner's data, as the grants' (identity-writes-grant). An app without
// it gets 403 at the route.
const moduleEndsOthers = `{"key":"identity-own-user","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":["end_other_sessions","change_password","change_email","enrol_factor","regenerate_recovery","start_link","link"]},{"field":"id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`

// operatorWritesClients is the row the app writes for an administrator (the person adminActor in the fixtures): the create and patch
// of a client. It is data on the kind and the actor; the Hook admits the operator-only values under the module's key alone, whatever it says.
const (
	operatorWritesClients = `{"key":"admin-writes-clients","when":{"all":[{"field":"$request.action","in":["create","patch"]},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"00000000-0000-4000-8000-0000000000ad"}]},"then":{"effect":"allow"}}`
	// seededClientRows are the rows of the table of oauth_client of an app of a provider that gives nothing else: the module's delete and the operator.
	seededClientRows = moduleDeletesClients + `,` + moduleCreatesClients + `,` + operatorWritesClients + `,` + identityReadsClients
	// identityReadsClients is the row that lets the consent's create of a grant check the edge to its client (`oauth_client_id`) with no person get row.
	identityReadsClients = `{"key":"identity-reads-clients","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
	// moduleCreatesClients is the row of a static client's seed record: the module's own create of it, judged by the seed tables at the first install.
	moduleCreatesClients = `{"key":"module-creates-clients","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
)

// moduleReadsUsers is the row the app writes for the link a door makes (a sign-up's verify, an accept of an invitation, with an identity proof): the
// create of the link names its user, and the check of that reference asks the rows for the module's get of the user, as the consent's does for a client
// (identityReadsClients). It is no start requirement: an app without it refuses the proof's link, and the door answers 403 (the sign-up before it writes anything).
const moduleReadsUsers = `{"key":"identity-reads-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`

// personReadsUsers is the row an app writes for whoever activates a key of another user (an administrator, for an agent's key): check A of the activate
// asks the activator's get of the key's actor, the user the key acts as, so the activator needs a row that reads that user (the mint asks the minter's
// own, ownUserRow).
const personReadsUsers = `{"key":"persons-read-users","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

// userTable, keyTable and noteTable are the tables of ownRows.
var (
	userTable = tableOf("user", "", ownUserRow, moduleWritesUser, moduleEndsOthers, moduleReadsUsers)
	keyTable  = tableOf("api_key", "", ownKeyReads, ownKeyWrites, personMints, personActivates, loginRequiredKeyRow, moduleEndsKeys)
	noteTable = tableOf("note", "", noteRows...)
)

// moduleEndsGrants is the row the app writes for the module (docs/identity.md "The rows the module needs"): the operator's or the host's
// revocation of a grant, no end user acting, is the module's own delete; a provider's start refuses to run without it.
const moduleEndsGrants = `{"key":"module-ends-grants","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":false},{"field":"$request.anonymous","eq":false}]},"then":{"effect":"allow"}}`

// moduleEndsKeys is the row the app writes for the module's own delete of a key (a revoke of a key, a password reset, Prune of the keys that expired):
// every app of the module needs one.
const moduleEndsKeys = `{"key":"module-ends-keys","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`

// moduleDeletesClients is the row the app writes for the module's own delete of a registered client (a registration that makes room, Prune): the
// start of a provider's app refuses to run without one.
const moduleDeletesClients = `{"key":"module-deletes-clients","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`

// ownSeed seeds the tables of the module's user and api_key, and extra: the seed of an app whose module is no provider (it has no oauth_grant).
// An extra table of oauth_grant makes the app a provider's: the module's rows of the signing keys and of the clients are added when extra has no
// table of them.
func ownSeed(extra ...string) []z0.Option {
	if tabled(extra, "oauth_grant") {
		for res, row := range map[string]string{"signing_key": moduleSigns(moduleKeys), "oauth_client": seededClientRows} {
			if !tabled(extra, res) {
				extra = append(extra, tableOf(res, "", row))
			}
		}
	}
	return seedOf(append([]string{userTable, keyTable}, extra...)...)
}

// tabled reports whether one of the seed entries is the table of res.
func tabled(entries []string, res string) bool {
	return slices.ContainsFunc(entries, func(s string) bool { return strings.Contains(s, `"resource":"`+res+`"`) })
}

// moduleSigns is the row the app writes for the module's own writes of the signing keys (docs/identity.md "The rows the module needs"): the add
// of the next key, the rotate and the retire the rotate queues; actions are the quoted names the row admits it to.
func moduleSigns(actions string) string {
	return `{"key":"module-signs","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":[` + actions + `]}]},"then":{"effect":"allow"}}`
}

// moduleKeys is moduleSigns for all three.
const moduleKeys = `"create","rotate","retire","rewrap"`

// providerSeed is ownSeed for the app of a provider: a table of oauth_grant and one of signing_key are the module's row alone when extra has none
// (the start refuses a provider's app without those rows).
func providerSeed(extra ...string) []z0.Option {
	for res, row := range map[string]string{"oauth_grant": moduleEndsGrants, "signing_key": moduleSigns(moduleKeys), "oauth_client": seededClientRows} {
		if !tabled(extra, res) {
			extra = append(extra, tableOf(res, "", row))
		}
	}
	return ownSeed(extra...)
}

// seedFor is ownSeed or providerSeed, by what m is: the OAuthGrant among its resources makes it a provider.
func seedFor(m *identity.Module, extra ...string) []z0.Option {
	if slices.ContainsFunc(m.Resources(), func(r z0.Interface) bool { _, ok := r.(identity.OAuthGrant); return ok }) {
		return providerSeed(extra...)
	}
	return ownSeed(extra...)
}

// ownerID owns the decision tables of these tests and ownerToken is its bearer, which the rigs' verifiers take first (withOwner): the
// rows a test changes while it runs are put in force through the API by their owner, as an app's are.
const ownerID, ownerToken = "00000000-0000-4000-8000-00000000000a", "the-owner-of-the-tables"

// withOwner is verify that also takes ownerToken for ownerID, a person.
func withOwner(verify z0.Verifier) z0.Verifier {
	return func(ctx context.Context, tok string) (z0.Principal, error) {
		if tok == ownerToken {
			return z0.Principal{Actor: ownerID, Kind: z0.KindPerson, Audience: []string{resource}}, nil
		}
		return verify(ctx, tok)
	}
}

// setTable puts a new version of the table of res in force through the API of the app at url: the owner adds it and activates it.
func setTable(t *testing.T, url, res, table string) {
	t.Helper()
	putTable(t, url, res, table, 200)
}

// putTable is setTable whose activation answers want: 422 is a version that drops a Need of a handler, refused with the table in force unchanged.
func putTable(t *testing.T, url, res, table string, want int) {
	t.Helper()
	var etag string // the If-Match of an activation: the ETag the decision had when last read
	call := func(method, path, body string, want int) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(method, url+path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		if strings.HasSuffix(path, "/activate") {
			req.Header.Set("If-Match", etag)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
		}
		if method == "GET" {
			etag = resp.Header.Get("ETag")
		}
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	ds, _ := call("GET", "/decisions?resource="+res, "", 200)["items"].([]any)
	if len(ds) != 1 {
		t.Fatalf("the decision of %s: %v", res, ds)
	}
	d, _ := ds[0].(map[string]any)["id"].(string)
	v, _ := call("POST", "/decision_versions", `{"decision_id":"`+d+`","table":`+table+`}`, 201)["id"].(string)
	call("GET", "/decisions/"+d, "", 200)
	call("POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`, want)
}

// flag and value are switches of a test's rows: a Store puts the rows they choose in force (sync, once the app runs; before, the seed reads them).
type (
	flag struct {
		atomic.Bool
		sync func()
	}
	value struct {
		atomic.Value
		sync func()
	}
)

func (f *flag) Store(v bool) {
	f.Bool.Store(v)
	if f.sync != nil {
		f.sync()
	}
}

func (f *value) Store(v any) {
	f.Value.Store(v)
	if f.sync != nil {
		f.sync()
	}
}

// breakTable removes the version in force of res from under its decision (the pointer's foreign key cannot dangle, a soft delete does the same
// for a reader): its rows cannot be read.
func breakTable(t *testing.T, pool *pgxpool.Pool, res string) {
	t.Helper()
	forceVersions(t, pool, res, "now()")
}

// mendTable brings the version in force of res back, so that the next version can be activated.
func mendTable(t *testing.T, pool *pgxpool.Pool, res string) {
	t.Helper()
	forceVersions(t, pool, res, "NULL")
}

// forceVersions sets deleted_at of the version in force of res, past the triggers of the table.
func forceVersions(t *testing.T, pool *pgxpool.Pool, res, at string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `ALTER TABLE decision_versions DISABLE TRIGGER USER;
		UPDATE decision_versions v SET deleted_at = `+at+` FROM decisions d WHERE d.resource = '`+res+`' AND v.id = d.active_version_id;
		ALTER TABLE decision_versions ENABLE TRIGGER USER`); err != nil {
		t.Fatal(err)
	}
}

// mailTable is the table of mail the app of a rig that lists the mail plugin writes: the module creates a mail, the plugin's handler ends it
// (docs/identity.md "The rows the module needs").
const mailTable = `{"name":"mail","resource":"mail","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
	`{"key":"identity-creates-mail","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},` +
	`{"key":"mail-ends-mail","when":{"all":[{"field":"$request.handler","eq":"mail"},{"field":"$request.action","in":["patch","update"]}]},"then":{"effect":"allow"}}]}}`

// mailOptions are the options of an app that lists the mail plugin, its Transport send: identity writes a mail, the plugin's handler delivers it
// (none with a nil send: the app has no mail plugin and nothing is sent).
func mailOptions(send mail.Transport) []z0.Option {
	if send == nil {
		return nil
	}
	_, plug := mail.New(send)
	return []z0.Option{plug, z0.WithSeed([]byte("[" + mailTable + "]"))}
}
