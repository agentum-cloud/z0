// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// The rows of these tests. The rows of the module's tables are the shipped ones (testdata/tables.json), read by key: no test writes one by hand,
// so none drifts from what the module ships. A test row (allowAllRow, a deny row a case adds) is a row of the test.
const allowAllRow = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`

// The shipped rows a test puts in a table of its own: what lets a user read their own record, a person read, rename or delete their own keys
// (core holds a key to api_keys:update and api_keys:delete), and mint one with an access token directly.
var (
	ownUserRow  = identity.ShippedRow("user", "own-record")
	ownKeyReads = identity.ShippedRow("api_key", "own-read")
	// ownKeyWrites are two rows: a login (a direct person, which carries no scope names) and a token that holds api_keys:update or api_keys:delete (core's check)
	ownKeyWrites = identity.ShippedRow("api_key", "own-change") + "," + identity.ShippedRow("api_key", "own-change-key")
	personMints  = identity.ShippedRow("api_key", "person-mints")
	// personActivates lets a person activate their own pending key (a person's create is judged as the activate too, so without it every
	// key a person makes stays pending and shows no value)
	personActivates = identity.ShippedRow("api_key", "person-activates")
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

// The shipped rows of the module's own writes (docs/identity.md "The rows the module needs"), by what they are called in these tests.
var (
	// moduleWritesUser is the module's create of a user (a sign-up, CreateUser, AddUser). The actions proof, change and factor are the module's own
	// confirmed facts (z0.Handler.Confirms): they need no row. The start refuses to run without this row.
	moduleWritesUser = identity.ShippedRow("user", "identity-writes-user")
	// moduleEndsOthers admits the module's overrides on the caller's own record ($request.handler = identity): end_other_sessions, change_password,
	// change_email, enrol_factor, regenerate_recovery and the link actions. An app without it gets 403 at the route.
	moduleEndsOthers = identity.ShippedRow("user", "identity-own-user")
	// moduleReadsUsers is the module's get of a user: the link a door makes, a session, a consent and a machine client name their user, and the
	// check of that reference asks the rows for the get.
	moduleReadsUsers = identity.ShippedRow("user", "identity-reads-users")
	// moduleEndsKeys is the module's own delete of a key (a revoke of a key, a password reset, Prune of the keys that expired).
	moduleEndsKeys = identity.ShippedRow("api_key", "module-ends-keys")
	// moduleEndsGrants is the operator's or the host's revocation of a grant, no end user acting: the module's own delete.
	moduleEndsGrants = identity.ShippedRow("oauth_grant", "module-ends-grants")
	// moduleDeletesClients is the module's own delete of a registered client (a registration that makes room, Prune), moduleCreatesClients the
	// module's create of a static client's seed record, identityReadsClients the get the consent's create of a grant makes of its client, and
	// operatorWritesClients the create and patch of an administrator (the person adminActor in the fixtures).
	moduleDeletesClients  = identity.ShippedRow("oauth_client", "module-deletes-clients")
	moduleCreatesClients  = identity.ShippedRow("oauth_client", "module-creates-clients")
	identityReadsClients  = identity.ShippedRow("oauth_client", "identity-reads-clients")
	operatorWritesClients = identity.ShippedRow("oauth_client", "admin-writes-clients")
	// seededClientRows are the rows of the table of oauth_client of an app of a provider that gives nothing else.
	seededClientRows = moduleDeletesClients + `,` + moduleCreatesClients + `,` + operatorWritesClients + `,` + identityReadsClients
)

// personReadsUsers is the row an app writes for whoever activates a key of another user (an administrator, for an agent's key): check A of the activate
// asks the activator's get of the key's actor, the user the key acts as, so the activator needs a row that reads that user (the mint asks the minter's
// own, ownUserRow).
const personReadsUsers = `{"key":"persons-read-users","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

// noteTable is the table of Note, the test's own resource: the one table of the rig that is not the module's.
var noteTable = tableOf("note", "", noteRows...)

// moduleSigns is the row the app writes for the module's own writes of the signing keys, for the tests of a table that admits it to fewer actions
// than the shipped row (module-signs): actions are the quoted names the row admits it to.
func moduleSigns(actions string) string {
	return `{"key":"module-signs","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":[` + actions + `]}]},"then":{"effect":"allow"}}`
}

// moduleKeys is moduleSigns for all four.
const moduleKeys = `"create","rotate","retire","rewrap"`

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

// mintTable is the entry of api_key a test puts in force over the shipped one when it wants an app with no row for the activate of a key (a
// person's create stays pending): the reads, the changes, a person's mint and the module's delete of the shipped rows, and extra rows of the test.
func mintTable(extra ...string) string {
	return identity.ShippedEntry("api_key", identity.Keep("own-read", "own-change", "own-change-key", "person-mints", "module-ends-keys"), identity.After(extra...))
}

// activatorUsers is the entry of user of the tests of an activate by a person who is not the key's actor: the shipped rows, and the row that
// lets a person read a user (personReadsUsers).
func activatorUsers() string { return identity.ShippedEntry("user", identity.After(personReadsUsers)) }

// narrow puts the tables (seed entries, as tableOf and identity.ShippedEntry make them) in force through the API of the app at url, over the
// shipped rows the rig started on: a test that needs a table narrower or wider than the shipped one says so here, as the owner of the tables would.
func narrow(t *testing.T, url string, entries ...string) {
	t.Helper()
	for _, e := range entries {
		var x struct {
			Resource string
			Table    json.RawMessage
		}
		if err := json.Unmarshal([]byte(e), &x); err != nil {
			t.Fatal(err)
		}
		setTable(t, url, x.Resource, string(x.Table))
	}
}
