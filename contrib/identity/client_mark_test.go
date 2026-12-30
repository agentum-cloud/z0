// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// The tests of ClientMark (z0-laws Z0laws/Chunks.lean, "What the Go must satisfy"): a client whose metadata document changed has its mark raised
// in the transaction that stores the document, and its grants are ended after it, a chunk at a time.

const (
	// personEnds lets the consent of a person end their own stale grant at any kind (a document client's consents are at the agent kind; the
	// own-grants-end-by-identity names person only)
	personEnds = `{"key":"person-ends","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	// noChunk refuses the module's own end (no actor, kind unknown) of a grant of the scopes notes:write offline_access: a chunk of the pass
	noChunk = `{"key":"no-chunk","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"unknown"},{"field":"scopes","eq":"notes:write offline_access"}]},"then":{"effect":"deny"}}`
)

// markRig is a document client with refresh tokens whose app's rows of oauth_grant are rows before the person's own create, widen and end.
func markRig(t *testing.T, rows ...string) *docRig {
	t.Helper()
	r, _ := newDocRig(t, true, func(string) z0.Option {
		return platformtest.Fixture([]byte(grantRows(append(rows, personCreates, personPatches, personEnds)...)))
	}, func(string) z0.Option { return grantsHeard() })
	r.set(markDoc(r.id, false), 200, "")
	return r
}

// markDoc is the document of the rig, with a second redirect address when changed.
func markDoc(id string, changed bool) string {
	edit := map[string]any{"grant_types": []string{"authorization_code", "refresh_token"}}
	if changed {
		edit["redirect_uris"] = []string{cb, "https://app.example.com/cb2"}
	}
	return metaDoc(id, edit)
}

// change serves the changed document and has it fetched: the first transaction and the pass run in the /authorize that fetches it.
func (r *docRig) change(t *testing.T) {
	t.Helper()
	r.expire(t, false)
	r.set(markDoc(r.id, true), 200, "")
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= 500 {
		t.Fatalf("the changed document: %d %s", w.Code, w.Body)
	}
}

// asksConsent says an /authorize of the person for scope goes to the consent page, after the login.
func asksConsent(t *testing.T, r *docRig, email, scope string) bool {
	t.Helper()
	a := newAgent(t, r.m)
	_, chal := pkce()
	w := a.do("GET", authz(r.client(), chal, "scope", scope), nil)
	if strings.HasPrefix(w.Header().Get("Location"), "/login") {
		w = a.login(reqID(w), email, goodPassword)
	}
	return strings.HasPrefix(w.Header().Get("Location"), "/consent")
}

// listed is how many grants the account page of the user lists.
func listed(t *testing.T, r *docRig, user string) int {
	t.Helper()
	return countRows(t, r.pool, `SELECT count(*) FROM (`+grantsSQL+`) g`, user, maxApps, nil, nil)
}

func refreshForm(r *docRig, token string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {r.id}}
}

// ClientMark (the Go test list): three grants and their tokens, chunks of one, the second chunk refused by a row. The pass stops after the first;
// every grant is refused at /authorize, every old token is refused, the account page lists none of them, also once the document row is erased
// in the middle of the pass (the mark is no part of it); a consent after the mark over the grant the pass could not end makes a new grant with its
// own scopes only, and the next prune ends the rest and leaves it.
// Law: ClientMark.marked_needs_new_consent
// Law: ClientMark.marked_unlisted
// Law: ClientMark.old_tokens_ended
// Law: ClientMark.pass_converges
// Law: ClientMark.above_mark_new
func TestAChangedDocumentEndsItsGrantsAChunkAtATimeBehindTheMark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := markRig(t, noChunk)
	r.m.chunk = 1
	people := []struct{ email, scope, id string }{{"ann@example.com", "notes:read offline_access", ""}, {"bob@example.com", "notes:write offline_access", ""},
		{"cy@example.com", "notes:read offline_access", ""}}
	pairs := make([]map[string]any, len(people))
	for i := range people {
		people[i].id = signed(t, r.m, people[i].email, goodPassword, true)
		pairs[i] = issued(t, r.m, r.client(), people[i].email, "scope", people[i].scope)
	}
	r.change(t)
	live := func() int {
		return countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", r.id)
	}
	if n := live(); n != 2 { // the first chunk ended ann's, the second was refused at bob's and the pass stopped
		t.Fatalf("%d live grants after the pass, want 2", n)
	}
	check := func(when string) {
		t.Helper()
		for i, p := range people {
			if !asksConsent(t, r, p.email, p.scope) {
				t.Errorf("%s: the /authorize of %s answers with no new consent", when, p.email)
			}
			if _, err := r.m.Verify(ctx, pairs[i]["access_token"].(string)); err == nil {
				t.Errorf("%s: the old access token of %s verifies", when, p.email)
			}
			if st, out, _ := newAgent(t, r.m).token(refreshForm(r, pairs[i]["refresh_token"].(string))); st == http.StatusOK {
				t.Errorf("%s: the old refresh token of %s answers %v", when, p.email, out)
			}
			if n := listed(t, r, p.id); n != 0 {
				t.Errorf("%s: the account page of %s lists %d grants", when, p.email, n)
			}
		}
	}
	check("the pass stopped")
	exec(t, r.pool, `DELETE FROM client_metadata WHERE url = $1`, r.id) // the document row evicted and erased in the middle of the pass
	check("the document row erased")

	// bob consents to the new document: his stale grant is ended in the consent and made anew with the scopes he asks alone
	pair := issued(t, r.m, r.client(), "bob@example.com", "scope", "notes:read offline_access")
	p, err := r.m.Verify(ctx, pair["access_token"].(string))
	if err != nil || strings.Contains(strings.Join(p.Scopes, " "), "notes:write") {
		t.Fatalf("the consent after the mark: %+v %v, want notes:read alone", p, err)
	}
	if _, err := r.m.prune(appCtx(r.m)); err != nil {
		t.Fatal(err)
	}
	if n := live(); n != 1 {
		t.Errorf("%d live grants after the prune, want bob's new one", n)
	}
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND actor_id = $2 AND revoked_at IS NULL AND deleted_at IS NULL AND scopes = 'notes:read offline_access'", r.id, people[1].id); n != 1 {
		t.Errorf("bob's new grant: %d", n)
	}
	if _, err := r.m.Verify(ctx, pair["access_token"].(string)); err != nil {
		t.Errorf("a chunk ended the grant consented after the mark: %v", err)
	}
	if n := listed(t, r, people[1].id); n != 1 {
		t.Errorf("the account page of bob lists %d grants, want his new one", n)
	}
}

// ClientMark (refuseAtMark): a consent stamped at or below the mark of its client (a mark an hour ahead, as a leading clock stamped a grant) is
// refused and writes no grant.
// The control: ClientMark.consent_below_mark_grows_pick.
func TestAConsentAtOrBelowTheMarkIsRefused(t *testing.T) {
	t.Parallel()
	r := markRig(t)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	exec(t, r.pool, `INSERT INTO identity.client_marks VALUES ($1, now() + interval '1 hour')`, r.id)
	_, chal := pkce()
	if code, w := newAgent(t, r.m).code(r.client(), "ann@example.com", chal); code != "" || w.Code < 400 {
		t.Errorf("a consent below the mark: code %q, %d", code, w.Code)
	}
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1", r.id); n != 0 {
		t.Errorf("%d grants written below the mark", n)
	}
}

// ClientMark (the stamp): updated_at is written by a consent alone: a patch of a stale grant, even the module's own, is refused and leaves the
// stamp the mark compares as it was.
func TestAPatchOfAStaleGrantIsRefusedAndKeepsItsStamp(t *testing.T) {
	t.Parallel()
	r := markRig(t, noChunk)
	signed(t, r.m, "bob@example.com", goodPassword, true)
	issued(t, r.m, r.client(), "bob@example.com", "scope", "notes:write offline_access") // the pass cannot end it (noChunk)
	r.change(t)
	var gid string
	var before time.Time
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text, updated_at FROM oauth_grants WHERE client_id = $1 AND deleted_at IS NULL`, r.id).Scan(&gid, &before); err != nil {
		t.Fatal(err)
	}
	err := z0.Do(appCtx(r.m), z0.AsHandler(r.m.self), func(tx z0.Tx) error {
		_, err := tx.Patch("oauth_grant", gid, map[string]any{"scopes": "notes:read offline_access"})
		return err
	})
	if err == nil {
		t.Error("a patch of a stale grant was written")
	}
	var after time.Time
	if err := r.pool.QueryRow(context.Background(), `SELECT updated_at FROM oauth_grants WHERE id = $1`, gid).Scan(&after); err != nil || !after.Equal(before) {
		t.Errorf("the stamp of the grant moved: %v -> %v (%v)", before, after, err)
	}
}

// race runs write in a SERIALIZABLE transaction of its own that reads (read) before the module's first transaction of a changed document commits
// and writes after it: the write or its commit is a serialization failure (the raise read what it writes, and it read the mark the raise wrote).
func race(t *testing.T, r *docRig, read, write func(context.Context, pgx.Tx) error) {
	t.Helper()
	ctx := context.Background()
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := read(ctx, tx); err != nil {
		t.Fatal(err)
	}
	r.change(t)
	err = write(ctx, tx)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "40001" {
		t.Errorf("the write that read before the raise and wrote after it: %v, want a serialization failure", err)
	}
}

// ClientMark (isolation, the consent): a consent that read the mark before the raise and writes its grant after it cannot commit; its retry is
// refused at the mark (its instant, before the raise, is at or below it).
func TestAConsentRacingTheRaiseIsRunAgainAndRefused(t *testing.T) {
	t.Parallel()
	r := markRig(t)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	issued(t, r.m, r.client(), "ann@example.com", "scope", "notes:read offline_access")
	bob := signed(t, r.m, "bob@example.com", goodPassword, true)
	var at time.Time
	race(t, r, func(ctx context.Context, tx pgx.Tx) error {
		var refused bool
		if err := tx.QueryRow(ctx, `SELECT now(), now() <= identity.client_mark($1)`, r.id).Scan(&at, &refused); err != nil || refused {
			return errors.Join(err, errors.New("refused before the raise"))
		}
		_, err := tx.Exec(ctx, liveOrStale, bob, r.id, apiRes)
		return err
	}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
			VALUES (gen_random_uuid(), 1, $3, $3, $1, $2, 'notes:read', $4, 'agent')`, bob, r.id, at, apiRes)
		return err
	})
	var refused bool
	if err := r.pool.QueryRow(context.Background(), consentAtMark, at, r.id).Scan(&refused); err != nil || !refused {
		t.Errorf("the retry of the consent at its instant: refused %v (%v), want refused at the mark", refused, err)
	}
}

// ClientMark (isolation, the code's issue): an issue that read the grant live before the raise and inserts its code after it cannot commit; its
// retry finds no live grant.
func TestACodeRacingTheRaiseIsRunAgainAndFindsNoGrant(t *testing.T) {
	t.Parallel()
	r := markRig(t, noChunk) // the grant stays, dead behind the mark
	ann := signed(t, r.m, "ann@example.com", goodPassword, true)
	issued(t, r.m, r.client(), "ann@example.com", "scope", "notes:write offline_access")
	var g grantRow
	race(t, r, func(ctx context.Context, tx pgx.Tx) error {
		var found bool
		var err error
		if g, found, err = liveGrant(ctx, tx, ann, r.id, byAudience, apiRes); err != nil || !found {
			return errors.Join(err, errors.New("no live grant before the raise"))
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, client_id, grant_id)
			VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), 'code', gen_random_uuid()::text, $1, $2, $3, now(), 'pwd', now() + interval '1 minute', $4, $5)`, ann, g.scopes, apiRes, r.id, g.id)
		return err
	})
	if _, found, err := liveGrant(context.Background(), r.pool, ann, r.id, byAudience, apiRes); err != nil || found {
		t.Errorf("the retry of the issue finds a live grant: %v %v", found, err)
	}
}

// ClientMark (isolation, the refresh): a rotation that read its parent before the raise and inserts the new pair after it cannot commit; its retry
// is refused (the parent ended in the raise).
func TestARefreshRacingTheRaiseIsRunAgainAndRefused(t *testing.T) {
	t.Parallel()
	r := markRig(t)
	ann := signed(t, r.m, "ann@example.com", goodPassword, true)
	pair := issued(t, r.m, r.client(), "ann@example.com", "scope", "notes:read offline_access")
	race(t, r, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM token WHERE client_id = $1 AND kind = 'refresh' AND deleted_at IS NULL`, r.id).Scan(&n); err != nil || n != 1 {
			return errors.Join(err, errors.New("no live refresh token before the raise"))
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, client_id)
			VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), 'refresh', gen_random_uuid()::text, $1, 'notes:read', $2, now(), 'pwd', now() + interval '1 hour', $3)`, ann, apiRes, r.id)
		return err
	})
	if st, out, _ := newAgent(t, r.m).token(refreshForm(r, pair["refresh_token"].(string))); st == http.StatusOK {
		t.Errorf("the retry of the refresh: %v", out)
	}
}

// ClientMark, client_marks bounded (the security scan of 1b395ca0): the hourly prune deletes a mark that judges no grant (two hours past, every grant of its
// client at or below it ended) and keeps one with a live grant at or below it, one of an hour and one not yet past, so a stranger who cycles documents of their own
// (each changed: a mark raised, no consent) leaves no mark behind.
// Law: ClientMark.marked_needs_new_consent
func TestThePruneDeletesTheMarksThatJudgeNoGrant(t *testing.T) {
	t.Parallel()
	r := markRig(t, noChunk)
	ann := signed(t, r.m, "ann@example.com", goodPassword, true)
	issued(t, r.m, r.client(), "ann@example.com", "scope", "notes:write offline_access") // the pass cannot end it (noChunk): live at the mark
	r.change(t)
	const ended, ahead = "https://ended.example.com/client", "https://ahead.example.com/client"
	exec(t, r.pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, deleted_at, actor_id, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now(), now(), now(), $1, $2, 'notes:read', $3, 'agent')`, ann, ended, apiRes) // its one grant, ended
	exec(t, r.pool, raiseMark, ended)
	exec(t, r.pool, `INSERT INTO identity.client_marks VALUES ($1, now() + interval '1 hour')`, ahead)
	for i := range 20 { // the stranger's documents
		exec(t, r.pool, raiseMark, fmt.Sprintf("https://stranger.example.com/%d", i))
	}
	exec(t, r.pool, `UPDATE identity.client_marks SET consents_after = consents_after - interval '121 minutes' WHERE client_id NOT IN ($1, $2)`, ahead, r.id)
	const young = "https://young.example.com/client" // no grant stands at it, and a page of the consent from before it may still be open
	exec(t, r.pool, raiseMark, young)
	exec(t, r.pool, `UPDATE identity.client_marks SET consents_after = consents_after - interval '1 hour' WHERE client_id = $1`, young)
	r.m.chunk = 7
	_, err := r.m.prune(appCtx(r.m)) // the chunk of ann's grant is refused (noChunk): the step's error, the marks pruned all the same
	var kept string
	if e := r.pool.QueryRow(context.Background(), `SELECT string_agg(client_id, ' ' ORDER BY client_id) FROM identity.client_marks`).Scan(&kept); e != nil {
		t.Fatal(e)
	}
	if want := ahead + " " + r.id + " " + young; kept != want {
		t.Errorf("the marks after the prune (%v): %q, want %q", err, kept, want)
	}
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", r.id); n != 1 || !asksConsent(t, r, "ann@example.com", "notes:write offline_access") {
		t.Errorf("ann's grant under the kept mark: %d live, or answered with no new consent", n)
	}
}

// ClientMark, the mark's delete: a grant at or below the mark that is not ended keeps the mark, also when it is stale
// by its person's cut or its person is disabled (no reader takes it then, yet it is not ended); a person enabled again is asked for a new consent.
// Law: ClientMark.marked_needs_new_consent
func TestAStaleGrantNotEndedKeepsTheMark(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, set string }{{"cut", "credentials_changed_at = now()"}, {"disabled", "disabled_at = now()"}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := markRig(t, noChunk)
			ann := signed(t, r.m, "ann@example.com", goodPassword, true)
			issued(t, r.m, r.client(), "ann@example.com", "scope", "notes:write offline_access") // no chunk ends it (noChunk)
			r.change(t)
			exec(t, r.pool, `UPDATE users SET `+c.set+` WHERE id = $1`, ann)
			_, err := r.m.prune(appCtx(r.m)) // the chunks of ann's grant are refused: the steps' errors
			if n := countWhere(t, r.pool, "identity.client_marks", "client_id = $1", r.id); n != 1 {
				t.Fatalf("the mark over ann's grant (not ended, %s) after the prune (%v): %d marks, want it kept", c.name, err, n)
			}
			if c.name == "disabled" {
				exec(t, r.pool, `UPDATE users SET disabled_at = NULL WHERE id = $1`, ann)
				if !asksConsent(t, r, "ann@example.com", "notes:write offline_access") {
					t.Error("ann enabled again is answered on her grant to the old document with no new consent")
				}
			}
		})
	}
}

// ClientMark, the prune's resume (resumeMarked): one pass for each client, so a client whose chunk a row refuses for good stops its own pass
// alone, and the grant of another client left at or below its mark (a crash cut its pass) is ended in the same prune.
func TestARefusedChunkOfOneClientDoesNotStopAnothersResume(t *testing.T) {
	t.Parallel()
	r := markRig(t, noChunk)
	ann := signed(t, r.m, "ann@example.com", goodPassword, true)
	issued(t, r.m, r.client(), "ann@example.com", "scope", "notes:write offline_access") // refused for good (noChunk)
	r.change(t)
	const other = "https://other.example.com/client"
	exec(t, r.pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'notes:read offline_access', $3, 'agent')`, ann, other, apiRes)
	exec(t, r.pool, raiseMark, other)
	_, err := r.m.prune(appCtx(r.m))
	if err == nil || !strings.Contains(err.Error(), "client "+r.id) {
		t.Errorf("the prune's error: %v, want the refused pass of %s named", err, r.id)
	}
	live := func(c string) int {
		return countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", c)
	}
	if n, k := live(other), live(r.id); n != 0 || k != 1 {
		t.Errorf("live grants after the prune: %d of the other client (want 0), %d of the refused one (want 1)", n, k)
	}
}

// ClientMark, the mark's delete racing a raise (control: a delete whose read came before a second raise erases the new mark): the delete, its
// snapshot taken before the raise commits, is a serialization failure, and the new mark stands.
func TestAMarkDeleteRacingARaiseFailsAndTheNewMarkStands(t *testing.T) {
	t.Parallel()
	r := markRig(t)
	ctx := context.Background()
	const c = "https://raced.example.com/client"
	exec(t, r.pool, raiseMark, c)
	exec(t, r.pool, `UPDATE identity.client_marks SET consents_after = consents_after - interval '3 hours'`)
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var old, raised time.Time
	if err := tx.QueryRow(ctx, `SELECT consents_after FROM identity.client_marks WHERE client_id = $1`, c).Scan(&old); err != nil { // the delete's snapshot
		t.Fatal(err)
	}
	exec(t, r.pool, raiseMark, c) // the second raise commits
	if _, err = tx.Exec(ctx, deadMarks, idsPerSet); err == nil {
		err = tx.Commit(ctx)
	}
	if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "40001" {
		t.Errorf("the delete that read before the raise: %v, want a serialization failure", err)
	}
	if err := r.pool.QueryRow(ctx, `SELECT consents_after FROM identity.client_marks WHERE client_id = $1`, c).Scan(&raised); err != nil || !raised.After(old) {
		t.Errorf("the mark after the race: %v (%v), want the raised one above %v", raised, err, old)
	}
}

// The prune writes its rows a chunk at a time: in chunks of one, every expired token is ended.
func TestThePruneEndsItsRowsAChunkAtATime(t *testing.T) {
	t.Parallel()
	r := markRig(t)
	for _, email := range []string{"ann@example.com", "bob@example.com"} {
		signed(t, r.m, email, goodPassword, true)
		issued(t, r.m, r.client(), email, "scope", "notes:read offline_access")
	}
	exec(t, r.pool, `UPDATE token SET expires_at = now() - interval '1 second' WHERE deleted_at IS NULL`)
	if n := countWhere(t, r.pool, "token", "deleted_at IS NULL"); n < 2 {
		t.Fatalf("%d live tokens to prune", n)
	}
	r.m.chunk = 1
	if _, err := r.m.prune(appCtx(r.m)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, r.pool, "token", "deleted_at IS NULL"); n != 0 {
		t.Errorf("%d expired tokens left by a prune in chunks of one", n)
	}
}
