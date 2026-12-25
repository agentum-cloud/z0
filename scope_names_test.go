// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// G2 (Scopes.one_op_one_scope): every operation of the catalogue has one scope of its own, named by Resource.ScopeName; a PATCH asks
// ":patch" and a PUT ":update", a list ":list" and a get ":read", and a File's upload, download and open each ask their own.

// kindedToken makes ann act with the Kind of X-Kind (a person when none) and, when X-Scopes is given, a checked token that holds exactly those.
var kindedToken = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if model.ActorFrom(r.Context()).ID == "" {
			a := model.Actor{ID: "ann", Kind: KindPerson}
			if k := r.Header.Get("X-Kind"); k != "" {
				a.Kind = model.Kind(k)
			}
			if s := r.Header.Get("X-Scopes"); s != "" {
				a.Token = &model.Token{Scopes: strings.Fields(s), Check: true}
			}
			r = r.WithContext(model.WithActor(r.Context(), a))
		}
		next.ServeHTTP(w, r)
	})
})

// scopeWorld serves a purchase (a move), a rot (a Digest with a previous digest: activate and regenerate) and a claim (a File), each with an
// allow-all table, and answers as ann.
func scopeWorld(t *testing.T, mk appMaker, claimRows string) *flowWorld {
	t.Helper()
	seeds := seedTables(table{Purchase{}, "[" + allowRow + "]"}, table{Rot{}, "[" + allowRow + "]"}, table{Claim{}, claimRows})
	return worldOf(t, mk, []Interface{Purchase{}, Rot{}, Claim{}}, append([]Option{owned, kindedToken}, seeds...)...)
}

// made creates a record of path as ann with no token to check and answers its path.
func (w *flowWorld) made(path, body string, h ...string) string {
	w.t.Helper()
	code, b := w.scoped("", "POST", path, body, h...)
	if code != 201 {
		w.t.Fatalf("POST %s: %d %s", path, code, b)
	}
	return path + "/" + idOf(w.t, b)
}

// refusedFor fails unless the answer is the 403 that names scope.
func refusedFor(t *testing.T, what string, code int, body, scope string) {
	t.Helper()
	if got, sc := problemOf(body); code != 403 || got != "insufficient_scope" || sc != scope {
		t.Errorf("%s: want 403 insufficient_scope for %q, got %d %s", what, scope, code, body)
	}
}

// TestEveryOperationHasItsOwnScopeName (test 1): in a fixture with a move, a Digest that rotates and a File, each row of the catalogue has
// the scope its name says (a get's is read), and the names are listed once.
func TestEveryOperationHasItsOwnScopeName(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Rot{}, Claim{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range ops {
		verb := o.Name
		if verb == "get" {
			verb = "read"
		}
		if _, suffix, _ := strings.Cut(o.Scope, ":"); o.Name != "batch" && suffix != verb {
			t.Errorf("%s: the scope is %q, want <plural>:%s", o.ID, o.Scope, verb)
		}
	}
	names, err := Scopes(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"purchases:list", "purchases:read", "purchases:patch", "purchases:update", "purchases:pay", "rots:activate", "rots:regenerate",
		"claims:upload_receipt", "claims:download_receipt", "claims:open_receipt", "decisions:evaluate", "billing:audit"} {
		if !slices.Contains(names, want) {
			t.Errorf("Scopes lacks %q", want)
		}
	}
	for i, n := range names {
		if slices.Contains(names[:i], n) {
			t.Errorf("Scopes names %q twice", n)
		}
	}
}

// TestAPatchAndAPutAskTheirOwnScopes (test 2): an update-only token is refused a PATCH and commits the PUT; a read-only token gets the record
// and is refused the list; each refusal names the scope that is missing.
func TestAPatchAndAPutAskTheirOwnScopes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		one := w.made("/purchases", `{}`)
		merge := []string{"Content-Type", "application/merge-patch+json"}
		code, b := w.scoped("purchases:read purchases:update", "PATCH", one, `{"note":"n"}`, append(merge, "If-Match", w.etag(one))...)
		refusedFor(t, "a PATCH with only update", code, b, "purchases:patch")
		if code, b = w.scoped("purchases:update", "PUT", one, `{"status":"new","note":"n"}`, "If-Match", w.etag(one)); code != 200 {
			t.Errorf("a PUT with only update: %d %s", code, b)
		}
		if code, b = w.scoped("purchases:patch", "PATCH", one, `{"note":"m"}`, append(merge, "If-Match", w.etag(one))...); code != 200 {
			t.Errorf("a PATCH with only patch: %d %s", code, b)
		}
		code, b = w.scoped("purchases:read purchases:patch", "PUT", one, `{"status":"new","note":"n"}`, "If-Match", w.etag(one))
		refusedFor(t, "a PUT with only patch", code, b, "purchases:update")
		if code, b = w.scoped("purchases:read", "GET", one, ""); code != 200 {
			t.Errorf("a get with only read: %d %s", code, b)
		}
		code, b = w.scoped("purchases:read", "GET", "/purchases", "")
		refusedFor(t, "a list with only read", code, b, "purchases:list")
		if code, b = w.scoped("purchases:list", "GET", "/purchases", ""); code != 200 {
			t.Errorf("a list with only list: %d %s", code, b)
		}
		code, b = w.scoped("purchases:list", "GET", one, "")
		refusedFor(t, "a get with only list", code, b, "purchases:read")
	})
}

// TestAnActionPatchedWithAnotherEditAsksThePatchScope (test 3): a PATCH that makes the edge of pay and edits a field outside its Input asks
// ":patch" as well; inside the Input the action's scope alone commits.
func TestAnActionPatchedWithAnotherEditAsksThePatchScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		merge := []string{"Content-Type", "application/merge-patch+json"}
		one := w.made("/purchases", `{}`)
		code, b := w.scoped("purchases:read purchases:pay", "PATCH", one, `{"status":"paid","note":"n"}`, append(merge, "If-Match", w.etag(one))...)
		refusedFor(t, "pay and a note with only pay", code, b, "purchases:patch")
		if code, b = w.scoped("purchases:pay purchases:patch", "PATCH", one, `{"status":"paid","note":"n"}`, append(merge, "If-Match", w.etag(one))...); code != 200 {
			t.Errorf("pay and a note with both: %d %s", code, b)
		}
		two := w.made("/purchases", `{}`)
		if code, b = w.scoped("purchases:cancel", "PATCH", two, `{"status":"cancelled","cancel_reason":"x"}`, append(merge, "If-Match", w.etag(two))...); code != 200 {
			t.Errorf("a cancel with its reason, with only cancel: %d %s", code, b)
		}
	})
}

// TestADigestActivatesAndRegeneratesUnderItsOwnScope (test 4): the activate and the regenerate of a Digest resource ask their own names, and
// ":update" no longer opens them.
func TestADigestActivatesAndRegeneratesUnderItsOwnScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		one := w.made("/rots", `{"name":"a"}`, "X-Kind", "agent") // an agent's create is pending: a person activates it
		code, b := w.scoped("rots:read rots:update", "POST", one+"/activate", "", "If-Match", w.etag(one))
		refusedFor(t, "an activate with only update", code, b, "rots:activate")
		if code, b = w.scoped("rots:activate", "POST", one+"/activate", "", "If-Match", w.etag(one)); code != 200 {
			t.Errorf("an activate with only activate: %d %s", code, b)
		}
		code, b = w.scoped("rots:read rots:update", "POST", one+"/regenerate", "", "If-Match", w.etag(one))
		refusedFor(t, "a regenerate with only update", code, b, "rots:regenerate")
		if code, b = w.scoped("rots:regenerate", "POST", one+"/regenerate", "", "If-Match", w.etag(one)); code != 200 {
			t.Errorf("a regenerate with only regenerate: %d %s", code, b)
		}
	})
}

// TestAFileIsUploadedAndReadUnderItsOwnScope (test 5): the upload, the download and the open each pass with their own scope alone (no create,
// update or read), and are refused with the others'; a get row that denies still gives 404.
func TestAFileIsUploadedAndReadUnderItsOwnScope(t *testing.T) {
	t.Parallel()
	png := "\x89PNG\r\n\x1a\n"
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		code, b := w.scoped("claims:create claims:update claims:read", "POST", "/claims/receipt/upload", png, "Content-Type", "image/png")
		refusedFor(t, "an upload with create, update and read", code, b, "claims:upload_receipt")
		code, b = w.scoped("claims:upload_receipt", "POST", "/claims/receipt/upload", png, "Content-Type", "image/png")
		if code != 201 {
			t.Fatalf("an upload with only upload_receipt: %d %s", code, b)
		}
		var up struct{ ID string }
		_ = json.Unmarshal([]byte(b), &up)
		one := w.made("/claims", `{"title":"t","receipt":"`+up.ID+`"}`)
		for _, kind := range []string{"download", "open"} {
			code, b = w.scoped("claims:read claims:"+map[string]string{"download": "open", "open": "download"}[kind]+"_receipt", "GET", one+"/receipt/"+kind, "")
			refusedFor(t, "a "+kind+" with read and the other's scope", code, b, "claims:"+kind+"_receipt")
			if code, b = w.scoped("claims:"+kind+"_receipt", "GET", one+"/receipt/"+kind, ""); code != 200 || b != png {
				t.Errorf("a %s with only its own scope: %d %q", kind, code, b)
			}
		}
	})
	onPostgres(t, func(t *testing.T, mk appMaker) {
		deny := `[{"key":"no","when":{"field":"$request.action","eq":"get"},"then":{"effect":"deny"}},` + allowRow + `]`
		w := scopeWorld(t, mk, deny)
		_, b := w.scoped("", "POST", "/claims/receipt/upload", png, "Content-Type", "image/png")
		var up struct{ ID string }
		_ = json.Unmarshal([]byte(b), &up)
		one := w.made("/claims", `{"title":"t","receipt":"`+up.ID+`"}`)
		code, b := w.scoped("claims:download_receipt", "GET", one+"/receipt/download", "")
		if got, _ := problemOf(b); code != 403 || got != "forbidden" || strings.HasPrefix(b, png) {
			t.Errorf("a download of a record the get row denies: %d %s, want the 403 forbidden of its get", code, b)
		}
	})
}
