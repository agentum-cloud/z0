// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package erptest runs the ERP in a test, one world per test: the app on a database of its own (made from a template of the app's DDL), real
// tokens from contrib/identity (a person's login, an agent's consent, a standing agent's client_credentials), the owner the deploy declares,
// and the helpers of a request, a flow and a table. A test package calls Main from its TestMain. It is frozen once the base merges: a group adds
// the helpers it needs to its own test files.
package erptest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
	"github.com/agentum-cloud/z0/pgtest"
)

const (
	// Resource is the address of the app: the audience of its tokens and its issuer.
	Resource = "http://localhost:8080"
	// OwnerMail is the owner the deploy declares (Z0_OWNER): the owners author the tables and the flows.
	OwnerMail = "owner@example.com"
	// Password is the password of every person of a world.
	Password = "correct horse battery staple"
	// WebClient is the static client persons sign up and log in through (seed/identity.json, signup open).
	WebClient = "erp-web"
	// AssistantClient is the static client of ceiling agent a person consents to (a code grant): its tokens are the person, Via the client.
	AssistantClient = "erp-assistant"
	assistantCB     = "http://127.0.0.1:8765/agent"
	ddlEnv          = "ERP_DDL"
)

// kek is the key encryption key of every world: the signing keys and the mailed codes are sealed under it.
var kek = bytes.Repeat([]byte{0x5a}, 32)

// Main is the TestMain of a package of the ERP's tests: the binary run as `ddl` prints the app's DDL (a world's database is made from it, as a
// team makes theirs), else the tests run and pgtest's databases are dropped at the end.
func Main(m *testing.M) {
	_ = os.Setenv("Z0_OWNER", OwnerMail) // the environment of the deploy, set before any test runs
	if os.Getenv(ddlEnv) != "" {
		lazy, err := pgxpool.New(context.Background(), "") // ddl reads the declarations only: the pool never connects
		if err != nil {
			panic(err)
		}
		id, err := app.Identity(context.Background(), lazy, Resource)
		if err != nil {
			panic(err)
		}
		z0.Run(app.Schemas(id), append(slices.Clone(app.Seed), app.Plugins(id, func(context.Context, mail.Message) error { return nil })...)...) // exits
	}
	os.Exit(pgtest.Run(m))
}

var ddl = sync.OnceValues(func() (string, error) {
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), ddlEnv+"=1")
	out, err := cmd.Output()
	return string(out), err
})

// Option changes the world a test starts.
type Option func(*config)

type config struct {
	seeds    []z0.Option
	replaced bool
	extra    []func(*World) z0.Option
}

// Seed adds seed documents after the app's (a flow or a table of the test's own; a resource already seeded stops the start).
func Seed(docs ...[]byte) Option {
	return func(c *config) {
		for _, d := range docs {
			c.seeds = append(c.seeds, z0.WithSeed(d))
		}
	}
}

// Seeds replaces the app's seed documents by docs, in that order.
func Seeds(docs ...[]byte) Option {
	return func(c *config) { c.replaced, c.seeds = true, nil; Seed(docs...)(c) }
}

// With adds an option the world makes (a plugin with a test double of an outside party).
func With(f func(*World) z0.Option) Option { return func(c *config) { c.extra = append(c.extra, f) } }

// World is the app of one test on a database of its own.
type World struct {
	T    *testing.T
	App  *z0.App
	Pool *pgxpool.Pool
	ID   *identity.Module
	Mail *Mailbox

	mu    sync.Mutex
	tok   map[string]string // person -> access token of their login
	uid   map[string]string // person -> user id
	owner string            // the owner's login, made at its first use

	machines sync.Once // the owner's rows on machine clients and their secrets (Standing)
}

// New starts the app on a database of its own.
func New(t *testing.T, opts ...Option) *World {
	t.Helper()
	var c config
	for _, o := range opts {
		o(&c)
	}
	d, err := ddl()
	if err != nil {
		t.Fatalf("the ddl of the app: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	pool, err := pgxpool.New(ctx, pgtest.FromDDL(t, d))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the app is closed
	w := &World{T: t, Pool: pool, Mail: &Mailbox{}, tok: map[string]string{}, uid: map[string]string{}}
	if w.ID, err = app.Identity(ctx, pool, Resource); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.ID.Close)
	seeds := c.seeds
	if !c.replaced {
		seeds = append(slices.Clone(app.Seed), seeds...)
	}
	all := slices.Concat(seeds, app.Plugins(w.ID, w.Mail.send), []z0.Option{z0.WithPool(pool), z0.WithAuth(Resource, w.ID.Verify, w.ID.Issuer()), z0.WithKeyEncryptionKey(kek)})
	for _, f := range c.extra {
		all = append(all, f(w))
	}
	if w.App, err = z0.New(app.Schemas(w.ID), all...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.App.Close)
	return w
}

// Mailbox keeps the mail the app sends, as a person reads their inbox.
type Mailbox struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (m *Mailbox) send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

// Code waits for the newest mail of purpose to an address and answers its code (the mail is sent after the commit, by the outbox).
func (m *Mailbox) Code(t *testing.T, to, purpose string) string {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		m.mu.Lock()
		for i := len(m.msgs) - 1; i >= 0; i-- {
			if m.msgs[i].To == to && m.msgs[i].Purpose == purpose {
				c := m.msgs[i].Code
				m.mu.Unlock()
				return c
			}
		}
		m.mu.Unlock()
	}
	t.Fatalf("no %s mail to %s", purpose, to)
	return ""
}

// Do is one request as the token tok ("" for none): the status, the decoded answer and the headers. A form body (a=b&c=d) is sent as a form.
func (w *World) Do(tok, method, path, body string, hdr ...string) (int, map[string]any, http.Header) {
	w.T.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost:8080"
	switch {
	case method == "PATCH":
		req.Header.Set("Content-Type", "application/merge-patch+json")
	case body != "" && body[0] != '{' && body[0] != '[':
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	default:
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	w.App.ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m, rec.Header()
}

// Make creates a record as tok and answers its id; it fails the test when the create is refused.
func (w *World) Make(tok, path, body string) string {
	w.T.Helper()
	code, m, _ := w.Do(tok, "POST", path, body)
	id, _ := m["id"].(string)
	if code != 201 || id == "" {
		w.T.Fatalf("POST %s %s: %d %v", path, body, code, m)
	}
	return id
}

// Get is a record as tok; it fails the test on any answer but 200.
func (w *World) Get(tok, path string) map[string]any {
	w.T.Helper()
	code, m, _ := w.Do(tok, "GET", path, "")
	if code != 200 {
		w.T.Fatalf("GET %s: %d %v", path, code, m)
	}
	return m
}

// Items are the records of a list as tok.
func (w *World) Items(tok, path string) []map[string]any {
	w.T.Helper()
	var out []map[string]any
	for _, x := range asList(w.Get(tok, path)["items"]) {
		if r, ok := x.(map[string]any); ok {
			out = append(out, r)
		}
	}
	return out
}

func asList(v any) []any { l, _ := v.([]any); return l }

// etag is the ETag of the record at path as tok reads it now.
func (w *World) etag(tok, path string) string {
	_, _, h := w.Do(tok, "GET", path, "")
	return h.Get("ETag")
}

// Move makes the named action of the record at path as tok, with the version of the record now (body "" is {}); it answers the status.
func (w *World) Move(tok, path, action, body string) int {
	w.T.Helper()
	if body == "" {
		body = "{}"
	}
	code, _, _ := w.Do(tok, "POST", path+"/"+action, body, "If-Match", w.etag(tok, path))
	return code
}

// Patch merges body into the record at path as tok, with the version of the record now; it answers the status.
func (w *World) Patch(tok, path, body string) int {
	w.T.Helper()
	code, _, _ := w.Do(tok, "PATCH", path, body, "If-Match", w.etag(tok, path))
	return code
}

// Eventually waits for f, up to pgtest.Patience.
func (w *World) Eventually(what string, f func() bool) {
	w.T.Helper()
	for end := time.Now().Add(pgtest.Patience); !f(); time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			w.T.Fatalf("never: %s", what)
		}
	}
}

// Count is a count of the database (the test's look at a table the API does not show).
func (w *World) Count(q string, args ...any) int {
	w.T.Helper()
	var n int
	err := pgx.BeginTxFunc(context.Background(), w.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), q, args...).Scan(&n)
	})
	if err != nil {
		w.T.Fatal(err)
	}
	return n
}

// Mail is the address of the person name.
func Mail(name string) string { return name + "@example.com" }

// Person is the access token of the person name's login: the first call signs them up through erp-web and proves the address with the mailed
// code, which logs them in.
func (w *World) Person(name string) string {
	w.T.Helper()
	w.mu.Lock()
	tok := w.tok[name]
	w.mu.Unlock()
	if tok != "" {
		return tok
	}
	email := Mail(name)
	code, out, _ := w.Do("", "POST", "/auth/signup", fmt.Sprintf(`{"email":%q,"password":%q,"client_id":%q}`, email, Password, WebClient))
	if code != 202 {
		w.T.Fatalf("the sign-up of %s: %d %v", name, code, out)
	}
	tok = w.prove(email, out)
	var id string
	if err := w.Pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		w.T.Fatal(err)
	}
	w.mu.Lock()
	w.tok[name], w.uid[name] = tok, id
	w.mu.Unlock()
	return tok
}

// prove sends the mailed verify code of the challenge out and answers the access token of the login it makes.
func (w *World) prove(email string, out map[string]any) string {
	w.T.Helper()
	body := fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"verify","code":%q}`, out["challenge"], email, w.Mail.Code(w.T, email, "verify"))
	code, out, _ := w.Do("", "POST", "/auth/otp/verify", body)
	tok, _ := out["access_token"].(string)
	if code != 200 || tok == "" {
		w.T.Fatalf("the proof of %s: %d %v", email, code, out)
	}
	return tok
}

// UserID is the user id of the person name (signed up by Person).
func (w *World) UserID(name string) string {
	w.T.Helper()
	w.Person(name)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.uid[name]
}

// Owner is the access token of the owner's login: the deploy made the owner at the first start, unverified and with no password, and the
// owner proves the address with a mailed code.
func (w *World) Owner() string {
	w.T.Helper()
	w.mu.Lock()
	tok := w.owner
	w.mu.Unlock()
	if tok != "" {
		return tok
	}
	code, out, _ := w.Do("", "POST", "/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"verify"}`, OwnerMail))
	if code != 202 {
		w.T.Fatalf("the owner asks a code: %d %v", code, out)
	}
	tok = w.prove(OwnerMail, out)
	w.mu.Lock()
	w.owner = tok
	w.mu.Unlock()
	return tok
}

// OwnerID is the user id of the owner.
func (w *World) OwnerID() string {
	w.T.Helper()
	var id string
	if err := w.Pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = $1`, OwnerMail).Scan(&id); err != nil {
		w.T.Fatal(err)
	}
	return id
}

// consentKind is the hidden field of the consent page that names the kind it shows; the form posts it back.
var consentKind = regexp.MustCompile(`name="kind" value="([^"]*)"`)

// Consent is an access token of erp-assistant for the person name, by the code grant a browser walks: the person logs in at the pages,
// approves the consent, and the client redeems the code with its PKCE verifier. The token is the person, Via the client, of kind agent, held
// to the scopes asked (separated by spaces; "" asks every scope the client may have).
func (w *World) Consent(name, scopes string) string {
	w.T.Helper()
	w.Person(name)
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	verifier := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {AssistantClient}, "redirect_uri": {assistantCB}, "state": {"s"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if scopes != "" {
		q.Set("scope", scopes)
	}
	b := &browser{w: w, cookies: map[string]string{}}
	res := b.do("GET", "/authorize?"+q.Encode(), nil)
	code := ""
	for range 6 {
		loc := res.Header().Get("Location")
		u, err := url.Parse(loc)
		if err != nil || loc == "" {
			w.T.Fatalf("the consent of %s: %d %s", name, res.Code, res.Body)
		}
		switch {
		case strings.HasPrefix(loc, "/login"):
			b.do("GET", loc, nil)
			res = b.do("POST", "/login", url.Values{"request": {u.Query().Get("request")}, "csrf": {b.cookies["__Host-z0_csrf"]}, "username": {Mail(name)}, "password": {Password}})
		case strings.HasPrefix(loc, "/consent"):
			page := b.do("GET", loc, nil)
			kind := consentKind.FindStringSubmatch(page.Body.String())
			if page.Code != 200 || kind == nil {
				w.T.Fatalf("the consent page of %s: %d %s", name, page.Code, page.Body)
			}
			res = b.do("POST", "/consent", url.Values{"request": {u.Query().Get("request")}, "csrf": {b.cookies["__Host-z0_csrf"]}, "decision": {"approve"}, "kind": {kind[1]}})
		case strings.HasPrefix(loc, "/"):
			res = b.do("GET", loc, nil)
		default:
			code = u.Query().Get("code")
		}
		if code != "" {
			break
		}
	}
	if code == "" {
		w.T.Fatalf("no code for %s's consent: %d %s", name, res.Code, res.Body)
	}
	return w.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {assistantCB}, "code_verifier": {verifier}, "client_id": {AssistantClient}})
}

// token is the access token /token answers to the form.
func (w *World) token(form url.Values) string {
	w.T.Helper()
	code, out, _ := w.Do("", "POST", "/token", form.Encode())
	tok, _ := out["access_token"].(string)
	if code != 200 || tok == "" {
		w.T.Fatalf("/token %s: %d %v", form.Get("grant_type"), code, out)
	}
	return tok
}

// browser keeps the cookies of the pages.
type browser struct {
	w       *World
	cookies map[string]string
}

func (b *browser) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	body := ""
	if form != nil {
		body = form.Encode()
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = "localhost:8080"
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	res := httptest.NewRecorder()
	b.w.App.ServeHTTP(res, req)
	for _, c := range res.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return res
}

// Standing is an access token of a standing agent: a machine client of ceiling agent whose actor is the user name (signed up as a person
// first), by client_credentials. The token is that user with no Via, of kind agent, held to scopes (separated by spaces). The owner makes the
// client and its secret through the API, as an admin would, under rows the world adds at the first call (the app's seed names no admin).
func (w *World) Standing(name, scopes string) string {
	w.T.Helper()
	actor, o := w.UserID(name), w.Owner()
	w.machines.Do(func() {
		w.AddRows("user", ownerRow("owner-names-actors", w.OwnerID(), "get")) // the edge actor_id is read as the writer
		w.AddRows("oauth_client", ownerRow("owner-makes-machines", w.OwnerID(), "create", "get"))
		w.Put("oauth_client_secret", `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[`+
			ownerRow("owner-makes-secrets", w.OwnerID(), "create", "activate", "get")+`]}`) // a Digest create is judged as its activate too
	})
	c, out, _ := w.Do(o, "POST", "/oauth_clients", `{"name":"`+name+`","allowed_scopes":"`+scopes+`","kind_ceiling":"agent","token_endpoint_auth_method":"client_secret_post","signup":"closed","redirect_uris":[],"actor_id":"`+actor+`"}`)
	if c != http.StatusCreated {
		w.T.Fatalf("the machine client of %s: %d %v", name, c, out)
	}
	cid, _ := out["client_id"].(string)
	id, _ := out["id"].(string)
	if c, out, _ = w.Do(o, "POST", "/oauth_client_secrets", `{"oauth_client_id":"`+id+`"}`); c != http.StatusCreated {
		w.T.Fatalf("the secret of the machine client of %s: %d %v", name, c, out)
	}
	secret, _ := out["secret"].(string)
	return w.token(url.Values{"grant_type": {"client_credentials"}, "client_id": {cid}, "client_secret": {secret}})
}

// ownerRow lets the actor id do the actions on a resource (the world's owner, in a test).
func ownerRow(key, id string, actions ...string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$actor.id","eq":"` + id + `"},{"field":"$request.action","in":["` + strings.Join(actions, `","`) + `"]}]},"then":{"effect":"allow"}}`
}

// table is the decision of the resource's permission table, its id and the table in force; "" and nil for a resource with none.
func (w *World) table(resource string) (id string, table map[string]any) {
	w.T.Helper()
	ds := w.Items(w.Owner(), "/decisions?resource="+resource)
	if len(ds) == 0 {
		return "", nil
	}
	if len(ds) != 1 {
		w.T.Fatalf("the decision of %s: %v", resource, ds)
	}
	id, _ = ds[0]["id"].(string)
	vid, _ := ds[0]["active_version_id"].(string)
	table, _ = w.Get(w.Owner(), "/decision_versions/"+vid)["table"].(map[string]any)
	return id, table
}

// Put puts the table (a permission table, JSON) in force on the resource, as a new version by the owner; a resource with no table gets its
// decision first.
func (w *World) Put(resource, table string) {
	w.T.Helper()
	d, _ := w.table(resource)
	if d == "" {
		d = w.Make(w.Owner(), "/decisions", `{"name":"`+resource+`","resource":"`+resource+`"}`)
	}
	v := w.Make(w.Owner(), "/decision_versions", `{"decision_id":"`+d+`","table":`+table+`}`)
	if code := w.activateOn("decisions", d, v); code != 200 {
		w.T.Fatalf("activate the table of %s: %d", resource, code)
	}
}

// AddRows puts in force the table of the resource with the rows (JSON objects) added after its own, as a new version by the owner. A row may
// name a flow as {"flow": "<name>"}.
func (w *World) AddRows(resource string, rows ...string) {
	w.T.Helper()
	_, table := w.table(resource)
	for _, r := range rows {
		var row any
		if err := json.Unmarshal([]byte(r), &row); err != nil {
			w.T.Fatalf("a row of %s: %v", resource, err)
		}
		table["rows"] = append(asList(table["rows"]), row)
	}
	b, _ := json.Marshal(table)
	w.Put(resource, string(b))
}

// activateOn puts the version vid in force on its parent (in plural: "decisions", "flows") as the owner; it answers the status.
func (w *World) activateOn(plural, pid, vid string) int {
	w.T.Helper()
	path := "/" + plural + "/" + pid
	code, _, _ := w.Do(w.Owner(), "POST", path+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", w.etag(w.Owner(), path))
	return code
}

// Flow makes the flow of the definition as the owner and answers its id and the id of its version, not in force: write the rows that name it,
// then Activate.
func (w *World) Flow(name, def string) (fid, vid string) {
	w.T.Helper()
	fid = w.Make(w.Owner(), "/flows", `{"name":"`+name+`"}`)
	return fid, w.Make(w.Owner(), "/flow_versions", `{"flow_id":"`+fid+`","definition":`+def+`}`)
}

// Activate puts the version of a flow in force.
func (w *World) Activate(vid string) {
	w.T.Helper()
	fid, _ := w.Get(w.Owner(), "/flow_versions/"+vid)["flow_id"].(string)
	if code := w.activateOn("flows", fid, vid); code != 200 {
		w.T.Fatalf("activate the version %s: %d", vid, code)
	}
}

// FlowID is the id of the flow of the name (a seed's flow).
func (w *World) FlowID(name string) string {
	w.T.Helper()
	for _, f := range w.Items(w.Owner(), "/flows") {
		if f["name"] == name {
			id, _ := f["id"].(string)
			return id
		}
	}
	w.T.Fatalf("no flow %s", name)
	return ""
}

// Start starts a run of the flow by hand on the record, as the owner, and answers the run's id.
func (w *World) Start(fid, record string) string {
	w.T.Helper()
	return w.Make(w.Owner(), "/flow_runs", `{"flow_id":"`+fid+`","record_id":"`+record+`"}`)
}

// Runs are the runs of a flow.
func (w *World) Runs(fid string) []map[string]any {
	return w.Items(w.Owner(), "/flow_runs?flow_id="+fid)
}

// RunOn waits for the run of the flow that the record started, and answers it.
func (w *World) RunOn(fid, record string) string {
	w.T.Helper()
	var id string
	w.Eventually("the run of "+record, func() bool {
		for _, r := range w.Runs(fid) {
			if r["record_id"] == record {
				id, _ = r["id"].(string)
				return true
			}
		}
		return false
	})
	return id
}

// Ends waits for the run to leave running and answers its status.
func (w *World) Ends(run string) string {
	w.T.Helper()
	var s string
	w.Eventually("the end of the run "+run, func() bool {
		s, _ = w.Get(w.Owner(), "/flow_runs/"+run)["status"].(string)
		return s != "running"
	})
	return s
}

// Steps are the step rows of a run by node (the latest try of each).
func (w *World) Steps(run string) map[string]map[string]any {
	w.T.Helper()
	out := map[string]map[string]any{}
	for _, s := range w.Items(w.Owner(), "/flow_steps?flow_run_id="+run) {
		n, _ := s["node"].(string)
		out[n] = s
	}
	return out
}

// Code is the refusal code a step row kept ("" for none).
func Code(step map[string]any) string {
	o, _ := step["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	c, _ := no["code"].(string)
	return c
}

// WaitStatus is the status of the one wait of the run ("" for none).
func (w *World) WaitStatus(run string) string {
	w.T.Helper()
	ws := w.Items(w.Owner(), "/flow_waits?flow_run_id="+run)
	if len(ws) != 1 {
		return ""
	}
	s, _ := ws[0]["status"].(string)
	return s
}
