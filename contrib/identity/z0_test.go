// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

const resource = "http://localhost"

// verify: the token "t-<id>" is the user <id>, for the API and for /mcp (no kind); "p-<id>" is the same user as a person.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	if id, ok := strings.CutPrefix(tok, "t-"); ok && id != "" {
		return z0.Principal{Actor: id, Audience: []string{resource, resource + "/mcp"}}, nil
	}
	if id, ok := strings.CutPrefix(tok, "p-"); ok && id != "" {
		return z0.Principal{Actor: id, Kind: z0.KindPerson, Audience: []string{resource, resource + "/mcp"}}, nil
	}
	return z0.Principal{}, z0.ErrInvalidToken
}

// Probe is a resource that anyone may create: the version a z0 write gives is what the module must give.
type Probe struct{ z0.Schema }

func (Probe) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(20)} }

// rig is the one rig whose tokens are also verify's (t-<id>, p-<id>), with Probe, which anyone may create, and the application's User when the
// test gives it in place of the module's (user).
type rig struct{ *tokRig }

func newRig(t *testing.T, user z0.Interface, ddl string) *rig {
	t.Helper()
	sp := rigSpec{bare: true, schemas: []z0.Interface{Probe{}}, app: []z0.Option{platformtest.Fixture([]byte("[" + tableOf("probe", "", allowAllRow) + "]"))},
		ddl: `CREATE TABLE probes (id uuid PRIMARY KEY, version bigint NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
		created_by text, created_kind text, created_via text, updated_by text, deleted_at timestamptz, deleted_by text, name text NOT NULL)`}
	if ddl != "" {
		sp.ddl += ";" + ddl
	}
	if user != nil {
		sp.resources = func(rs []z0.Interface) []z0.Interface {
			return append(slices.DeleteFunc(rs, func(i z0.Interface) bool { _, ok := i.(identity.User); return ok }), user)
		}
	}
	r := buildRig(t, sp)
	r.foreign.Store(z0.Verifier(verify))
	return &rig{r}
}

func (r *rig) do(t *testing.T, method, path, token, body string, hdr ...string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func TestTheModuleTablesHaveNoReadyMadeReplacement(t *testing.T) {
	t.Parallel()
	r := &rig{buildRig(t, rigSpec{bare: true, edit: func(c *identity.Config) { c.Issuer = resource }})}
	r.foreign.Store(z0.Verifier(verify))
	for _, name := range []string{"user", "session", "api_key", "oauth_client", "oauth_grant", "login_identity", "invitation", "signing_key"} {
		code, body, _ := r.do(t, "GET", "/catalogue.json?resource="+name+"&view=templates", "p-ann", "")
		var view struct {
			Templates []any
			Left      struct {
				Templates []string
				Why       string
			} `json:"left_out"`
		}
		if code != 200 || json.Unmarshal([]byte(body), &view) != nil || len(view.Templates) != 0 || len(view.Left.Templates) != 5 || !strings.Contains(view.Left.Why, "identity") {
			t.Errorf("%s: %d, offered %d, left out %v", name, code, len(view.Templates), view.Left)
		}
	}
}

// TestUserThroughZ0: a row the module wrote reads like a row z0 wrote, and nobody reads or writes another's.
func TestUserThroughZ0(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil, "")
	ann, err := r.m.CreateUser(r.app.Context(context.Background()), "ann@example.com", false)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := r.m.CreateUser(r.app.Context(context.Background()), "bob@example.com", false)
	if err != nil {
		t.Fatal(err)
	}
	code, body, hdr := r.do(t, "GET", "/users/"+ann.ID, "t-"+ann.ID, "")
	if code != 200 {
		t.Fatalf("GET own: %d %s", code, body)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got["id"] != ann.ID || got["email"] != "ann@example.com" || got["version"] != float64(1) {
		t.Errorf("record: %v", got)
	}
	for _, k := range []string{"created_at", "updated_at"} {
		if s, _ := got[k].(string); s == "" {
			t.Errorf("%s is missing: %v", k, got)
		}
	}
	if strings.Contains(body, "password") || strings.Contains(body, "argon2") {
		t.Errorf("a hash or a password in the record: %s", body)
	}
	// the version and the ETag of a row z0 wrote itself
	code, pb, phdr := r.do(t, "POST", "/probes", "t-"+ann.ID, `{"name":"x"}`)
	if code != 201 {
		t.Fatalf("POST /probes: %d %s", code, pb)
	}
	var probe map[string]any
	_ = json.Unmarshal([]byte(pb), &probe)
	if probe["version"] != got["version"] || phdr.Get("ETag") != hdr.Get("ETag") || hdr.Get("ETag") == "" {
		t.Errorf("version/ETag differ from a z0 row: %v %q vs %v %q", got["version"], hdr.Get("ETag"), probe["version"], phdr.Get("ETag"))
	}
	// a stranger and an anonymous request
	for name, c := range map[string]struct {
		method, path, token, body string
	}{
		"get another":    {"GET", "/users/" + bob.ID, "t-" + ann.ID, ""},
		"get anonymous":  {"GET", "/users/" + ann.ID, "", ""},
		"list":           {"GET", "/users", "t-" + ann.ID, ""},
		"create":         {"POST", "/users", "t-" + ann.ID, `{"email":"eve@example.com"}`},
		"patch own":      {"PATCH", "/users/" + ann.ID, "t-" + ann.ID, `{"disabled_at":null,"email":"x@example.com"}`},
		"patch another":  {"PATCH", "/users/" + bob.ID, "t-" + ann.ID, `{"email":"x@example.com"}`},
		"put another":    {"PUT", "/users/" + bob.ID, "t-" + ann.ID, `{"email":"x@example.com"}`},
		"delete own":     {"DELETE", "/users/" + ann.ID, "t-" + ann.ID, ""},
		"delete another": {"DELETE", "/users/" + bob.ID, "t-" + ann.ID, ""},
		"batch":          {"POST", "/batch", "t-" + ann.ID, `{"operations":[{"op":"delete","resource":"users","id":"` + bob.ID + `","if_match":1}]}`},
	} {
		code, body, _ := r.do(t, c.method, c.path, c.token, c.body, "If-Match", hdr.Get("ETag"))
		if code != 401 && code != 403 && code != 404 && code != 412 && code != 422 && code != 428 { // 422: the Hook refuses a change of email before the Policy is asked
			t.Errorf("%s: %d %s", name, code, body)
		}
		if code == 200 || code == 201 || code == 204 {
			t.Errorf("%s was allowed: %d", name, code)
		}
	}
	for _, id := range []string{ann.ID, bob.ID} { // nothing changed
		a, _, ok, err := r.m.ExportedAccount(context.Background(), map[string]string{ann.ID: "ann@example.com", bob.ID: "bob@example.com"}[id])
		if err != nil || !ok || a.DisabledAt != nil || a.Email != strings.Split(a.Email, "@")[0]+"@example.com" {
			t.Errorf("user %s changed: %+v %v %v", id, a, ok, err)
		}
	}
	if code, body, _ := r.do(t, "GET", "/users/"+bob.ID, "t-"+bob.ID, ""); code != 200 {
		t.Errorf("bob reads bob: %d %s", code, body)
	}
}

// bearer adds a token to every request of a client.
type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

// TestUserThroughMCP: an agent with another user's token gets no record and no list, and cannot write.
func TestUserThroughMCP(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil, "")
	ann, _ := r.m.CreateUser(r.app.Context(context.Background()), "ann@example.com", false)
	bob, _ := r.m.CreateUser(r.app.Context(context.Background()), "bob@example.com", false)
	ctx := context.Background()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{"t-" + ann.ID}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	call := func(name string, args map[string]any) string {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if txt := call("open", map[string]any{"href": "/catalogue.json?resource=invitation&view=templates"}); !strings.Contains(txt, `"templates":[]`) || !strings.Contains(txt, "identity") {
		t.Errorf("templates of invitation: %s", txt)
	}
	for _, href := range []string{"/users/" + bob.ID, "/users"} {
		var out struct{ Status int }
		txt := call("open", map[string]any{"href": href})
		if err := json.Unmarshal([]byte(txt), &out); err != nil || (out.Status != 403 && out.Status != 404) {
			t.Errorf("open %s: %s", href, txt)
		}
		if strings.Contains(txt, "bob@example.com") {
			t.Errorf("open %s leaks: %s", href, txt)
		}
	}
	if txt := call("open", map[string]any{"href": "/users/" + ann.ID}); !strings.Contains(txt, `"status":200`) {
		t.Errorf("an agent reads its own user: %s", txt)
	}
}

// User is the application's own user: the fields of identity.User and a display name. The table is users, so the type is named User.
type User struct {
	z0.Schema
	identity.User
	onCreate func()
}

func (User) Fields() []z0.Field {
	return append(identity.User{}.Fields(), z0.String("display_name").MaxLen(50).Optional())
}

// Hook is the application's own, and does not call identity.User{}.Hook(): the module's members are still guarded by the engine (Only, Immutable,
// HookSet), not by the Hook. A write of the display name "make me a machine" sets the kind too (G-K1: a Hook that sets it).
func (u User) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpCreate && u.onCreate != nil {
			u.onCreate()
		}
		if req.Op != z0.OpCreate && rec["display_name"] == "make me a machine" {
			rec["person"] = false
		}
		return nil
	}
}

// The application would accept an address starting with a hyphen. It sees only the
// accepted writes, after the module has checked the address.
func TestTheHookOfUserRunsFirst(t *testing.T) {
	t.Parallel()
	called := false
	r := newRig(t, User{onCreate: func() { called = true }}, `ALTER TABLE users ADD COLUMN display_name text`)
	if err := r.m.MakeUserWithKey("-ann@example.com"); err == nil || !strings.Contains(err.Error(), "the address of a user") || called {
		t.Fatalf("bad address: %v, application's Hook called: %t", err, called)
	}
	if err := r.m.MakeUserWithKey("ann@example.com"); err != nil || !called {
		t.Fatalf("good address: %v, application's Hook called: %t", err, called)
	}
}

// An application's User whose Hook does not call the module's opens no member of the module: under rows that allow every write of a user, a
// person's actions are 403 and a PATCH of a member is 400, as with the module's Hook.
func TestAnAppUserHookCannotOpenAMember(t *testing.T) {
	t.Parallel()
	r := newRig(t, User{}, `ALTER TABLE users ADD COLUMN display_name text`)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	ann, err := r.m.CreateUser(r.app.Context(context.Background()), "ann@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	// the stamp first: its write folds the factor set again (users_mfa_fields), and the copy is then set by hand, so a PATCH of null is a change
	for _, q := range []string{`UPDATE users SET credentials_changed_at = now() WHERE id = $1`, `UPDATE users SET mfa_confirmed_at = now() WHERE id = $1`} {
		if _, err := r.pool.Exec(context.Background(), q, ann.ID); err != nil {
			t.Fatal(err)
		}
	}
	tok := "p-" + ann.ID
	etag := func() string { _, _, h := r.do(t, "GET", "/users/"+ann.ID, tok, ""); return h.Get("ETag") }
	for action, body := range actionBodies {
		if code, out, _ := r.do(t, "POST", "/users/"+ann.ID+"/"+action, tok, body, "If-Match", etag()); code != 403 {
			t.Errorf("%s: %d %s, want 403", action, code, out)
		}
	}
	for body, want := range memberPatches {
		if code, out, _ := r.do(t, "PATCH", "/users/"+ann.ID, tok, body, "If-Match", etag()); code != 400 || !strings.Contains(out, `"`+want+`"`) {
			t.Errorf("PATCH %s: %d %s, want 400 %s", body, code, out, want)
		}
	}
	if code, out, _ := r.do(t, "POST", "/users", tok, `{"email":"eve@example.com"}`); code != 403 {
		t.Errorf("POST /users: %d %s, want 403", code, out)
	}
	if code, out, _ := r.do(t, "PATCH", "/users/"+ann.ID, tok, `{"display_name":"Ann"}`, "If-Match", etag()); code != 200 {
		t.Errorf("the control, a field of the application: %d %s, want 200", code, out)
	}
}

// TestUserExtendedByEmbedding: the application's User, with a field of its own, is served, and the rows judge it.
func TestUserExtendedByEmbedding(t *testing.T) {
	t.Parallel()
	r := newRig(t, User{}, `ALTER TABLE users ADD COLUMN display_name text`)
	ann, _ := r.m.CreateUser(r.app.Context(context.Background()), "ann@example.com", false)
	bob, _ := r.m.CreateUser(r.app.Context(context.Background()), "bob@example.com", false)
	if code, body, _ := r.do(t, "GET", "/users/"+ann.ID, "t-"+ann.ID, ""); code != 200 || !strings.Contains(body, `"email":"ann@example.com"`) {
		t.Errorf("GET own: %d %s", code, body)
	}
	if code, _, _ := r.do(t, "GET", "/users/"+bob.ID, "t-"+ann.ID, ""); code != 404 {
		t.Errorf("GET another: %d", code)
	}
	// a person patches their own user under the rig's rows, which let a person read it and the module write it: a member the application added
	// is not open to the person
	code, body, h := r.do(t, "GET", "/users/"+ann.ID, "p-"+ann.ID, "")
	if code != 200 || h.Get("ETag") == "" {
		t.Fatalf("GET own as a person: %d %s", code, body)
	}
	if code, body, _ := r.do(t, "PATCH", "/users/"+ann.ID, "p-"+ann.ID, `{"display_name":"Ann"}`, "If-Match", h.Get("ETag")); code != 403 {
		t.Errorf("PATCH own display_name as a person: %d %s, want 403", code, body)
	}
	if n := r.countWhere(t, `SELECT count(*) FROM users WHERE display_name IS NOT NULL`); n != 0 {
		t.Errorf("%d users have a display_name written through the API", n)
	}
}

// countWhere runs a statement that returns one count.
func (r *rig) countWhere(t *testing.T, q string) (n int) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestGenerateFindsTheEmbeddedType: "z0 generate" lists a struct that embeds z0.Schema and identity.User, and, as documented, skips
// one that embeds identity.User alone.
func TestGenerateFindsTheEmbeddedType(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := `package schema

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

type User struct {
	z0.Schema
	identity.User
	onCreate func()
}

type Bare struct{ identity.User }
`
	if err := os.WriteFile(filepath.Join(dir, "user.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "run", "github.com/agentum-cloud/z0/cmd/z0", "generate", dir).CombinedOutput(); err != nil {
		t.Fatalf("z0 generate: %v\n%s", err, out)
	}
	gen, err := os.ReadFile(filepath.Join(dir, "schemas_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gen), "User{}") || strings.Contains(string(gen), "Bare") {
		t.Errorf("schemas_gen.go:\n%s", gen)
	}
}

// TestOpenAPI: the users resource has no hash column, and both routes are described with no security requirement.
func TestOpenAPI(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil, "")
	code, body, _ := r.do(t, "GET", "/openapi.json", "t-x", "")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var doc struct {
		Paths      map[string]map[string]json.RawMessage
		Components struct {
			Schemas map[string]struct{ Properties map[string]json.RawMessage }
		}
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/auth/signup", "/auth/login"} {
		var op struct{ Security []any }
		if err := json.Unmarshal(doc.Paths[p]["post"], &op); err != nil || op.Security == nil || len(op.Security) != 0 {
			t.Errorf("%s: %s %v", p, doc.Paths[p]["post"], err)
		}
	}
	props := doc.Components.Schemas["user"].Properties
	for _, f := range []string{"email", "email_verified_at", "disabled_at"} {
		if _, ok := props[f]; !ok {
			t.Errorf("user has no %s: %v", f, props)
		}
	}
	for f := range props {
		if strings.Contains(f, "hash") || strings.Contains(f, "password") {
			t.Errorf("user has the field %s", f)
		}
	}
}
