// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// G5e P3, the edges the module declares (RT97 decision 6): the secret and the grants of a client, the user a machine acts as, the tokens of a grant.

// personEndsGrants lets a person delete any grant: the row a person who deletes a client needs, for each grant the cascade ends.
const personEndsGrants = `{"key":"person-ends-grants","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`

// The edges oauth_client of the secret and of the grant are cascades: a person's delete of a client deletes its secret and every live grant, each by its
// own delete judged by its own rows. A grant row that refuses fails the whole delete (409 referenced) and leaves the client, the secret and the grant as
// they were; with the row the delete ends them all.
func TestAClientsDeleteEndsItsSecretAndGrants(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	ann, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	cid, id := r.create(t, confClient, auth)
	if c, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, auth...); c != http.StatusCreated {
		t.Fatalf("the secret: %d %v", c, out)
	}
	r.runSQL(t, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind, oauth_client_id)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'notes:read', 'https://a.example/api', 'person', $3::uuid)`, ann, cid, id)
	live := func() (client, secrets, grants int) {
		return r.rowsN(t, `SELECT count(*) FROM oauth_clients WHERE id = $1::uuid AND deleted_at IS NULL`, id), r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets WHERE oauth_client_id = $1::uuid AND deleted_at IS NULL`, id),
			r.rowsN(t, `SELECT count(*) FROM oauth_grants WHERE oauth_client_id = $1::uuid AND deleted_at IS NULL`, id)
	}
	if a, b, c := live(); a != 1 || b != 1 || c != 1 {
		t.Fatalf("before the delete: %d client, %d secret, %d grant, want 1 each", a, b, c)
	}
	setTable(t, r.srv.URL, "oauth_grant", rowsTable("", moduleEndsGrants)) // the rows keep ann's grant: only the module ends one (the shipped own-grants-end would let her)
	remove := func() int {
		code, _, _ := r.do(t, "DELETE", "/oauth_clients/"+id, "", "", append(auth, "If-Match", `"1"`)...)
		return code
	}
	if c := remove(); c != http.StatusConflict {
		t.Errorf("the delete of a client whose grant the rows keep: %d, want 409 referenced", c)
	}
	if a, b, c := live(); a != 1 || b != 1 || c != 1 {
		t.Errorf("after the refused delete: %d client, %d secret, %d grant, want everything as it was", a, b, c)
	}
	setTable(t, r.srv.URL, "oauth_grant", rowsTable("", moduleEndsGrants, personEndsGrants))
	if c := remove(); c != http.StatusNoContent && c != http.StatusOK {
		t.Fatalf("the delete with the row that ends the grants: %d", c)
	}
	if a, b, c := live(); a != 0 || b != 0 || c != 0 {
		t.Errorf("after the delete: %d client, %d secret, %d grant live, want none", a, b, c)
	}
}

// The user a machine acts as is a restrict edge: a delete of that user is 409 referenced while a live machine client acts as them, and nothing changes. A
// machine does not go with a person: its client is deleted first.
func TestTheUserAMachineActsAsIsRestricted(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	admin, tok := r.person(t, "ann@example.com")
	robot, err := identity.AddNonPerson(context.Background(), r.pool, "robot@example.com")
	if err != nil {
		t.Fatal(err)
	}
	auth := []string{"Authorization", "Bearer " + tok}
	setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers, anyAdminRow("admin-reads", admin, `"get"`), anyAdminRow("admin-deletes", admin, `"delete"`)))
	cid, _, err := identity.AddClient(context.Background(), r.pool, identity.ClientSpec{Name: "Robot", Method: "client_secret_post", Scopes: []string{"notes:read"}, Actor: robot})
	if err != nil {
		t.Fatal(err)
	}
	_, _, h := r.do(t, "GET", "/users/"+robot, "", "", auth...)
	c, out, _ := r.do(t, "DELETE", "/users/"+robot, "", "", append(auth, "If-Match", h.Get("ETag"))...)
	if c != http.StatusConflict || s(out, "code") != "referenced" {
		t.Errorf("the delete of the user a machine acts as: %d %v, want 409 referenced", c, out)
	}
	if n := r.rowsN(t, `SELECT count(*) FROM users WHERE id = $1::uuid AND deleted_at IS NULL`, robot); n != 1 {
		t.Errorf("the user is gone (%d live)", n)
	}
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL AND actor_id = $2::uuid`, cid, robot); n != 1 {
		t.Errorf("the machine client changed (%d live with its actor)", n)
	}
}

// A grant is soft-deleted: the delete keeps the token rows, ended in one statement (the edge token.grant, its Cascade). A row leaves the table only
// by its own erase (erase_after@token, no longer than its parent's window), so the erase of the deleted grant is refused while an ended token still
// names it, and goes once the token rows are erased.
func TestTheTokenGrantFKActsOnlyAtErase(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	const personErases = `{"key":"person-erases","when":{"all":[{"field":"$request.action","eq":"erase"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", ownGrants, moduleEndsGrants, personErases))
	gid, _, _ := l.grant(t, l.ann)
	tokens := func(where string) int {
		return l.r.count(t, `SELECT count(*) FROM token WHERE grant_id = '`+gid+`'`+where)
	}
	if tokens("") != 2 || tokens(" AND deleted_at IS NULL") != 2 {
		t.Fatalf("the grant's tokens before: %d, %d live, want 2 and 2", tokens(""), tokens(" AND deleted_at IS NULL"))
	}
	if c := l.del(t, l.annTok, "/oauth_grants/"+gid); c != http.StatusNoContent && c != http.StatusOK {
		t.Fatalf("the delete of the grant: %d", c)
	}
	if tokens("") != 2 || tokens(" AND deleted_at IS NULL") != 0 {
		t.Errorf("after the soft delete: %d token rows, %d live, want 2 kept and none live", tokens(""), tokens(" AND deleted_at IS NULL"))
	}
	if c, out, _ := l.r.do(t, "POST", "/oauth_grants/"+gid+"/erase", l.annTok, "", "If-Match", `"2"`); c != http.StatusConflict {
		t.Fatalf("the erase of a deleted grant its ended tokens still name: %d %v, want 409", c, out)
	}
	l.r.exec(t, `DELETE FROM token WHERE grant_id = $1`, gid) // the retention pass's erase of the token rows, which comes first
	c, out, _ := l.r.do(t, "POST", "/oauth_grants/"+gid+"/erase", l.annTok, "", "If-Match", `"2"`)
	if c != http.StatusNoContent {
		t.Fatalf("the erase of the deleted grant: %d %v", c, out)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`'`); n != 0 {
		t.Errorf("the erased grant is still a row")
	}
}

// Check A of core replaces the hand check of the secret's Hook: a person who may not get a client is told what a person is told of a client that is not
// there (400 unknown_reference, the same body), so a create cannot probe the clients it cannot see. A public client the person cannot get is no
// exception: the Hook says "public" only to a person who may get the client.
func TestASecretForAClientTheWriterCannotGetIsAnUnknownReference(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t, moduleDeletesClients, identityReadsClients, anyoneCreatesClients, ownClientGet)
	_, ann := r.person(t, "ann@example.com")
	_, bob := r.person(t, "bob@example.com")
	_, id := r.create(t, confClient, []string{"Authorization", "Bearer " + ann})
	post := func(tok, client string) (int, string, string) {
		c, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+client+`"}`, "Authorization", "Bearer "+tok)
		return c, s(out, "code"), s(out, "detail")
	}
	_, hiddenPub := r.create(t, pubClient, []string{"Authorization", "Bearer " + ann})
	hidden, hiddenCode, hiddenDetail := post(bob, id)
	hiddenPublic, hiddenPublicCode, hiddenPublicDetail := post(bob, hiddenPub)
	unknown, unknownCode, unknownDetail := post(bob, "00000000-0000-4000-8000-000000000999")
	if hidden != http.StatusBadRequest || unknown != http.StatusBadRequest || hiddenCode != "unknown_reference" || unknownCode != "unknown_reference" {
		t.Errorf("a client bob cannot get: %d %s, a client that is not there: %d %s, want 400 unknown_reference for both", hidden, hiddenCode, unknown, unknownCode)
	}
	if hiddenPublic != hidden || hiddenPublicCode != hiddenCode || hiddenPublicDetail != hiddenDetail || hiddenDetail != unknownDetail {
		t.Errorf("the answers differ: a hidden client %q, a hidden public client %d %q, one that is not there %q", hiddenDetail, hiddenPublic, hiddenPublicDetail, unknownDetail)
	}
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets`); n != 0 {
		t.Errorf("a refused create wrote a row: %d", n)
	}
}
