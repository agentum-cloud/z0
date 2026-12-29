// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Passkeys. A passkey is a credential and a factor: a person registers one with their own fresh
// login (begin_passkey, add_passkey: the WebAuthn Level 3 JSON forms, which SimpleWebAuthn's browser calls take and give unchanged), lists,
// renames and deletes their own through the resource passkey, signs in with one alone (POST {Prefix}/login/passkey: a login of two factors, the
// user verified on the authenticator) or answers a password login's second step with one. Every ceremony requires user verification,
// so every passkey login holds hwk and mfa. The verifier is the module's own (internal/webauthn, the standard library only).

// Passkey is the resource of a person's passkeys (the table passkeys): what is shown of one. The credential itself (its id, its public key, its
// counter, BE) is the Private row passkey_credential, shown to nobody. The module alone makes a passkey (add_passkey, z0.Handler.Only); its
// person reads, renames (name, the one member a PATCH writes) and deletes it, judged by the rows and, for the delete, by the credential-write
// check of the Hook. A delete is soft and is never undone (no restore: a deleted passkey verifies nothing), and the delete of the user ends them.
//
// Law: Passkey.pk_gives_no_authority
type Passkey struct{ z0.Schema }

// NoRestore: a deleted passkey stays deleted.
// Law: Passkey.deleted_verifies_nothing
func (Passkey) NoRestore() bool { return true }

// Fields of a passkey.
func (Passkey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MinLen(1).MaxLen(100).Comment("What the person calls the passkey; the one member a PATCH writes."),
		z0.String("aaguid").MaxLen(36).Optional().Immutable().Label("Model of the device, as a number").Comment("The AAGUID of the authenticator (WebAuthn §6.5.1), which names the passkey's provider; all zeros when the authenticator gives none."), //mutant:equivalent const-swap the module alone writes it (Only, Immutable), always uuidText's 36 characters

		z0.String("transports").MaxLen(200).Optional().Immutable().Comment("How the browser reached the authenticator (usb, nfc, ble, smart-card, hybrid, internal), separated by spaces."),
		z0.Bool("backup_state").Generated().Comment("The authenticator says the passkey is backed up (synced): as of its last use."),
		z0.Time("last_used_at").Generated().Comment("The last sign-in with the passkey."),
		z0.Time("registered_at").Generated().Comment("When the person registered the passkey: it never changes. created_at moves to the instant of each new password, which keeps the passkey."),
	}
}

// Edges: user is the person the passkey signs in. A delete of the user deletes their passkeys.
func (Passkey) Edges() []z0.Edge {
	return []z0.Edge{z0.To("user", User{}).Immutable().Cascade()}
}

// Hook holds a person's delete of a passkey to the credential-write check (credCheck: conditions 1 to 3, read in the delete's own transaction;
// condition 4 is the trigger passkeys_keep_signin): the principal is a person's own access token, the passkey's user (read from the row, never
// the caller's) is the actor, and the login the token belongs to (its session record, the sid) is live, fresh and, when a factor is on, of two
// factors. A login too old is the 401 step-up; any other refusal is the Hook's. The module's own delete (a cut: a factor reset, the
// proof of an address) passes, judged by the rows; another handler's is refused. The delete of a passkey whose user is gone (the
// cascade of the user's delete, by an administrator or by the person) asks nothing of the deleter: the user's delete is stored before its cascade
// runs, a gone user's passkey verifies nothing (selCredential reads can_login), and the rows judged the user's delete and judge this one
// (ends-with-user), as a session's Hook does.
func (Passkey) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, _ map[string]any) error {
		if req.Op != z0.OpDelete || req.Handler == handlerName {
			return nil
		}
		switch gone, err := userGone(ctx, asString(req.Old["user_id"])); {
		case err != nil:
			return err
		case gone:
			return nil
		case req.Handler != "":
			return errNotOwnLogin
		}
		c, err := passkeyDeleter(ctx, req)
		if err != nil {
			return err
		}
		switch err := credCheck(c); {
		case errors.Is(err, errStaleLogin):
			return z0.StepUp(int(reauthWindow.Seconds()))
		case err != nil:
			return err
		}
		return nil
	}
}

// userGone says the user uid is deleted, read raw through the write's own transaction (the user's own delete is stored when its cascade runs). A
// row that names no user is no row of a deleted one: false, so the check runs and fails closed.
func userGone(ctx context.Context, uid string) (bool, error) {
	if uid == "" {
		return false, nil
	}
	_, live, err := z0.ReaderFrom(ctx).Get("user", uid)
	return err == nil && !live, err
}

// passkeyDeleter reads, through the delete's own transaction, what the check asks of a person's delete: the passkey's user from the stored row,
// the login of the principal from its session record (live, the actor's, unexpired; its auth_time and amr: the login row, never the request's
// claims) and whether a factor of the actor is on (users.mfa_confirmed_at, the copy of the factor set, which holds only stamps above the cut).
func passkeyDeleter(ctx context.Context, req z0.Request) (credWrite, error) {
	p, _ := z0.PrincipalFrom(ctx)
	c := credWrite{p: p, owner: asString(req.Old["user_id"])}
	sid, _ := p.Claims["sid"].(string)
	if sid == "" || p.Actor == "" {
		return c, nil
	}
	rd := z0.ReaderFrom(ctx)
	s, live, err := rd.Get("session", sid)
	if err != nil {
		return c, err
	}
	expires, _ := instantOf(s["expires_at"])
	if live && strings.EqualFold(asString(s["user_id"]), p.Actor) && expires.After(req.At) {
		auth, _ := instantOf(s["auth_time"])
		c.live, c.fresh = true, !auth.Before(req.At.Add(-reauthWindow))
		c.mfa = slices.Contains(strings.Fields(asString(s["amr"])), amrMFA)
	}
	u, found, err := rd.Get("user", p.Actor)
	if err != nil {
		return c, err
	}
	c.factorOn = found && u["mfa_confirmed_at"] != nil
	return c, nil
}

// passkeyOnly is the one write of a passkey the module alone makes: its create, inside add_passkey.
var passkeyOnly = []z0.Need{{Resource: "passkey", Op: z0.OpCreate}}

// passkeySeed is the table of passkey the module seeds: its own create and its own delete (a cut), a person's read, rename and delete of their
// own passkeys, and the end of a passkey whose user is gone.
const passkeySeed = `{"name":"passkey","resource":"passkey","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"inputs":[` + userLiveInput + `],"rows":[` +
	`{"key":"identity-writes-passkey","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},` +
	`{"key":"module-ends-passkeys","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}},` +
	`{"key":"own-passkeys","when":{"all":[{"field":"$request.action","in":["get","list","patch","delete"]},{"field":"user_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` +
	endsWithUserRow + `]}}`

// The purpose of a challenge is its ceremony (WebAuthn Level 3 §7.1, §7.2). The statements below spell the values: a test reads each one whole.
const (
	ceremonyRegistration   = "registration"
	ceremonyAuthentication = "authentication"
)

// passkeyTTL is how long a ceremony's challenge lives, and the timeout its options ask of the browser.
const passkeyTTL = 5 * time.Minute

// passkeyWhat is the 503 text of the passkey routes.
const passkeyWhat = "the passkey could not be registered" // #nosec G101 -- an error text, no credential

var (
	passkeyBad   = &factorNo{http.StatusBadRequest, "invalid_passkey", "the answer of the authenticator is not valid for this registration"}
	passkeyTaken = &factorNo{http.StatusConflict, "passkey_registered", "this passkey is registered already"}
)

// challengeDigest is the stored digest of a ceremony's challenge (the base64url text the options carried, which clientDataJSON names).
func challengeDigest(challenge string) string { return z0.DigestOf("z0.passkey\x00" + challenge) }

// credentialDigest is the stored key of a credential id (its bytes).
func credentialDigest(id []byte) string { return z0.DigestOf("z0.passkey.id\x00" + webauthn.Text(id)) }

// userHandle is the user handle of a person's passkeys (WebAuthn §5.4.3): the 16 bytes of the user's id, no personal data.
func userHandle(id string) []byte {
	b, _ := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	return b
}

// uuidText is 16 bytes written as a UUID (an AAGUID).
func uuidText(b []byte) string {
	h := hex.EncodeToString(b)
	if len(h) != 32 {
		return ""
	}
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// transportNames are the transports of WebAuthn §5.8.4 a passkey keeps; any other a browser names is dropped.
var transportNames = []string{"usb", "nfc", "ble", "smart-card", "hybrid", "internal"}

// The statements of the ceremonies.
const (
	// insertRegChallenge: a registration's challenge, bound to the user ($2) and the session record of the caller's token ($3), while the user
	// can act; it returns the user's address
	insertRegChallenge = `INSERT INTO passkey_challenge (digest, purpose, bound, session, rp_id, expires_at)
		SELECT $1, 'registration', u.id::text, $3, $4, now() + $5::float8 * interval '1 second' FROM users u WHERE u.id = $2::uuid AND identity.can_login(u.id)
		RETURNING (SELECT email FROM users WHERE id = $2::uuid)`
	// insertAuthChallenge: an authentication's challenge, bound to the pending login it answers ($2) or to none
	insertAuthChallenge = `INSERT INTO passkey_challenge (digest, purpose, bound, session, rp_id, expires_at) VALUES ($1, 'authentication', $2, '', $3, now() + $4::float8 * interval '1 second')`
	// spendRegChallenge and spendAuthChallenge: the ceremony spends its challenge whatever follows (ONE row, deleted by its digest, purpose,
	// binding and session: of two ceremonies that present it one gets it), and goes on only with the row it got, unexpired
	// Law: Passkey.challenge_once
	spendRegChallenge  = `DELETE FROM passkey_challenge WHERE digest = $1 AND purpose = 'registration' AND bound = $2 AND session = $3 RETURNING rp_id, expires_at > now()`
	spendAuthChallenge = `DELETE FROM passkey_challenge WHERE digest = $1 AND purpose = 'authentication' AND bound = $2 AND session = '' RETURNING rp_id, expires_at > now()`
	// insertCredential: the credential of a new passkey, while its user can act
	insertCredential = `INSERT INTO passkey_credential (passkey_id, user_id, credential_digest, credential_id, public_key, alg, sign_count, backup_eligible, uv_initialized)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, true WHERE identity.can_login($2::uuid)`
	// selCredential: the live credential of an id (its digest), of a passkey not deleted, made above its user's cut K, of a user who can act. A
	// passkey alone ($2 false: no second step) must also have been registered or used above that cut: one that a password reset or change kept as a
	// second factor ([Identity.passwordStamp]) signs nobody in alone until it has answered the second step of a login
	// Law: Passkey.cut_kills_passkey
	selCredential = `SELECT c.id::text, c.passkey_id::text, c.user_id::text, c.public_key, c.sign_count, c.backup_eligible FROM passkey_credential c
		JOIN passkeys p ON p.id = c.passkey_id
		WHERE c.credential_digest = $1 AND c.deleted_at IS NULL AND p.deleted_at IS NULL AND c.uv_initialized AND identity.can_login(p.user_id)
		  AND p.created_at > identity.cut('K', p.user_id) AND ($2 OR greatest(c.created_at, p.last_used_at) > identity.cut('K', p.user_id))` // #nosec G101 -- a SQL query
	// passkeyFlags and passkeyUsed write the Generated members of a passkey (as touchKey a key's): its backup state at the registration, and with
	// its last use at a sign-in. No version changes: a use is no edit. now() is the database's clock, as the created_at of a credential is, and the cut K may
	// be of an app whose clock runs ahead of it: a use or a registration within that lead after the cut counts as one of before it, so the passkey is
	// refused alone (never let in) until it answers a second step after the lead.
	passkeyFlags = `UPDATE passkeys SET backup_state = $2, registered_at = now() WHERE id = $1`
	passkeyUsed  = `UPDATE passkeys SET backup_state = $2, last_used_at = now() WHERE id = $1`
	// keepPasskeys makes the live passkeys of the user $1 live above the stamp $2 of the password reset or change that keeps them
	// ([Identity.passwordStamp]); one that a cut ended before stays dead. created_at is then that instant, and registered_at stays what it is: the credential's own
	// (written here too for a passkey made before the column was).
	// Law: ResetFactors.facs_reset
	keepPasskeys = `UPDATE passkeys p SET created_at = $2::timestamptz + interval '1 microsecond',
			registered_at = coalesce(p.registered_at, (SELECT c.created_at FROM passkey_credential c WHERE c.passkey_id = p.id))
		WHERE user_id = $1 AND deleted_at IS NULL AND created_at > identity.cut('K', $1::uuid)`
)

// beginPasskey is the override of the action begin_passkey of the user, POST /users/{id}/begin_passkey (a person's own fresh login, with the
// second factor when one is on: the credential-write check, also asked again at add_passkey's commit): the rows judge the action, and a challenge bound to
// the user and to the caller's session record is kept (its digest) for passkeyTTL. The answer is PublicKeyCredentialCreationOptionsJSON (§5.4,
// §5.1.8): the RP, the user (its handle the id's 16 bytes, no personal data), the challenge, ES256, EdDSA and RS256, a discoverable credential
// with user verification required, attestation none, and the user's passkeys excluded.
func (m *Identity) beginPasskey(w http.ResponseWriter, r *http.Request) {
	if p, tokenID, ok := personOnSelf(w, r); ok {
		m.optionsFor(w, r, p, tokenID)
	}
}

// optionsFor is what POST /users/{id}/begin_passkey does for the person p whose login is the row tokenID: the page of a new passkey too (factors.go).
func (m *Identity) optionsFor(w http.ResponseWriter, r *http.Request, p z0.Principal, tokenID string) {
	ctx, c, ch := r.Context(), caller{id: p.Actor, tokenID: tokenID}, randomID(32)
	var email string
	var exclude []map[string]any
	if done, _ := m.callerTx(w, r, c, true, passkeyWhat, z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		tx := platform.SQL(dtx)
		email, exclude = "", nil
		if e := lockUser(ctx, tx, c.id); e != nil {
			return nil, e
		}
		if no, e := credentialOK(dtx, c, p, t); no != nil || e != nil {
			return no, e
		}
		if e := actUser(dtx, c.id, userActionBeginPasskey, nil); e != nil { // the rows judge it first: a refused one has written nothing
			return nil, e
		}
		switch e := tx.QueryRow(ctx, insertRegChallenge, challengeDigest(ch), c.id, t.family, m.opt.rpID, passkeyTTL.Seconds()).Scan(&email); {
		case errors.Is(e, pgx.ErrNoRows):
			return nil, errCannotAct
		case e != nil:
			return nil, e
		}
		rows, e := tx.Query(ctx, `SELECT c.credential_id, coalesce(p.transports, '') FROM passkey_credential c JOIN passkeys p ON p.id = c.passkey_id
			WHERE p.user_id = $1 AND p.deleted_at IS NULL ORDER BY p.created_at`, c.id)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var id, transports string
			if e := rows.Scan(&id, &transports); e != nil {
				return nil, e
			}
			d := map[string]any{"type": "public-key", "id": id}
			if ts := strings.Fields(transports); len(ts) > 0 {
				d["transports"] = ts
			}
			exclude = append(exclude, d)
		}
		return nil, rows.Err()
	}); !done {
		return
	}
	params := make([]map[string]any, 0, len(webauthn.Algorithms))
	for _, a := range webauthn.Algorithms {
		params = append(params, map[string]any{"type": "public-key", "alg": a})
	}
	if exclude == nil {
		exclude = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"rp":                     map[string]any{"id": m.opt.rpID, "name": m.opt.rpID},
		"user":                   map[string]any{"id": webauthn.Text(userHandle(c.id)), "name": email, "displayName": email},
		"challenge":              ch,
		"pubKeyCredParams":       params,
		"timeout":                passkeyTTL.Milliseconds(),
		"excludeCredentials":     exclude,
		"authenticatorSelection": map[string]any{"residentKey": "required", "requireResidentKey": true, "userVerification": "required"},
		"attestation":            "none",
		"extensions":             map[string]any{"credProps": true},
	})
}

// maxCeremony is the largest body of a ceremony's answer: an attestation object of "none" is a few hundred bytes; a packed one with a chain a
// few kilobytes.
const maxCeremony = 64 << 10

// readCeremony reads the JSON body of a ceremony's answer into v, at most maxCeremony bytes; it answers 413, 415 or 400 itself and returns false
// then. Members the module does not read (a newer browser's) are ignored, as SimpleWebAuthn's server does.
func readCeremony(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || ct != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "unsupported_media", "the body is application/json", 0)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCeremony)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			problem(w, http.StatusRequestEntityTooLarge, "body_too_large", "the body is too large", 0)
			return false
		}
		problem(w, http.StatusBadRequest, "invalid_record", "the body is not the JSON of a WebAuthn answer", 0)
		return false
	}
	return true
}

// registrationIn is the body of add_passkey: a RegistrationResponseJSON (§5.1, SimpleWebAuthn's startRegistration) and, optional, the name
// of the passkey.
type registrationIn struct {
	ID       string `json:"id"`
	RawID    string `json:"rawId"`
	Type     string `json:"type"`
	Response struct {
		ClientDataJSON    string   `json:"clientDataJSON"`
		AttestationObject string   `json:"attestationObject"`
		Transports        []string `json:"transports"`
	} `json:"response"`
	Name string `json:"name"`
}

// addPasskey is the override of the action add_passkey of the user, POST /users/{id}/add_passkey: the RegistrationResponseJSON of the options
// begin_passkey answered. In ONE Do as the person (SERIALIZABLE), at its commit: the challenge is spent first, whatever follows (bound to the
// user and to the session of the caller's token: a challenge begun by another session, of the same user too, serves nothing), the
// credential-write check runs in the same snapshot, the response is verified (§7.1: the client data, the authenticator data with UV, the
// key and its algorithm), the credential id must be registered nowhere (a deleted passkey's included), the passkey is made above the user's cut
// K, the rows judge the action, and the person is told. A person with no unused recovery code gets a set with it ([firstCodes]), for the day the passkey is
// lost. 201 {passkey_id, recovery_codes}, the codes an empty list for one who has some; a refused answer is 400 invalid_passkey, an id registered already 409
// passkey_registered, a stale login the 401 step-up, a login of one factor while a factor is on 403 mfa_login_required.
//
// Law: Passkey.stored_by_owner
func (m *Identity) addPasskey(w http.ResponseWriter, r *http.Request) {
	p, tokenID, ok := personOnSelf(w, r)
	if !ok {
		return
	}
	var in registrationIn
	if readCeremony(w, r, &in) {
		m.registerPasskey(w, r, p, tokenID, in)
	}
}

// registerPasskey is what POST /users/{id}/add_passkey does with what it read, for the person p whose login is the row tokenID: the page of a new passkey
// too (factors.go).
func (m *Identity) registerPasskey(w http.ResponseWriter, r *http.Request, p z0.Principal, tokenID string, in registrationIn) {
	credID, e1 := webauthn.Base64(in.RawID)
	cd, e2 := webauthn.Base64(in.Response.ClientDataJSON)
	att, e3 := webauthn.Base64(in.Response.AttestationObject)
	challenge, e4 := webauthn.ChallengeOf(cd)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Passkey"
	}
	if errors.Join(e1, e2, e3, e4) != nil || in.Type != "public-key" || in.ID != in.RawID || utf8.RuneCountInString(name) > 100 {
		problem(w, http.StatusBadRequest, "invalid_record", "the body is not a RegistrationResponseJSON (a name has at most 100 characters)", 0)
		return
	}
	var transports []string
	for _, t := range in.Response.Transports {
		if slices.Contains(transportNames, t) && !slices.Contains(transports, t) {
			transports = append(transports, t)
		}
	}
	ctx, c := r.Context(), caller{id: p.Actor, tokenID: tokenID}
	var id string
	var codes []string
	done, refused := m.callerTell(w, r, c, true, passkeyWhat, z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow, tell func(Message) error) (*factorNo, error) {
		tx := platform.SQL(dtx)
		id = ""
		if e := lockUser(ctx, tx, c.id); e != nil {
			return nil, e
		}
		var rp string
		var live bool
		// Law: Passkey.challenge_bound
		switch e := tx.QueryRow(ctx, spendRegChallenge, challengeDigest(challenge), c.id, t.family).Scan(&rp, &live); {
		case errors.Is(e, pgx.ErrNoRows):
			return passkeyBad, nil
		case e != nil:
			return nil, e
		case !live:
			return passkeyBad, nil
		}
		if no, e := credentialOK(dtx, c, p, t); no != nil || e != nil {
			return no, e
		}
		cred, e := webauthn.VerifyRegistration(webauthn.Expect{Type: webauthn.TypeCreate, Challenge: challenge, Origins: m.opt.origins, RPID: rp}, cd, att, webauthn.Algorithms)
		if e != nil || !bytes.Equal(cred.ID, credID) {
			slog.Warn("identity: a passkey's registration is refused", "user", c.id, "error", e)
			return passkeyBad, nil
		}
		var taken, dead bool
		var email string
		if e := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM passkey_credential WHERE credential_digest = $1), $2::timestamptz <= identity.cut('K', $3::uuid), email FROM users WHERE id = $3::uuid`,
			credentialDigest(cred.ID), z0.At(ctx), c.id).Scan(&taken, &dead, &email); e != nil {
			return nil, e
		}
		switch {
		case dead: // a credential change committed first and this Do ran again: the passkey would be dead at its making
			return callerStale, nil
		case taken:
			// Law: Passkey.cid_unique
			return passkeyTaken, nil
		}
		if e := actUser(dtx, c.id, userActionAddPasskey, nil); e != nil { // the rows judge it
			return nil, e
		}
		rec, e := dtx.Create("passkey", map[string]any{"name": name, "aaguid": uuidText(cred.AAGUID), "transports": list(transports), "user_id": c.id})
		if e != nil {
			return nil, e
		}
		id = asString(rec["id"])
		if e := wrote(tx.Exec(ctx, insertCredential, id, c.id, credentialDigest(cred.ID), webauthn.Text(cred.ID), webauthn.Text(cred.Key), cred.Alg, int64(cred.SignCount), cred.BE)); e != nil {
			return nil, e
		}
		if _, e := tx.Exec(ctx, passkeyFlags, id, cred.BS); e != nil {
			return nil, e
		}
		if codes, e = firstCodes(dtx, c.id, email, locale(r), tell); e != nil { // after the passkey, which turned the factor on
			return nil, e
		}
		return nil, m.notice(dtx, Message{To: email, Purpose: PurposeFactorAdded, Locale: locale(r)}) // in the transaction of the passkey: never lost
	})
	switch {
	case refused:
		m.event(r, "passkey", "refused", "user", c.id)
	case done:
		m.event(r, "passkey", "ok", "user", c.id, "passkey", id)
		writeJSON(w, http.StatusCreated, map[string]any{"passkey_id": id, "recovery_codes": codes})
	}
}

// passkeyOptionsBody is the body of login/passkey/options: nothing for a login by a passkey alone (the options never depend on who asks: no
// user is named), or the challenge of the second step a password login answered (401 mfa_required).
var passkeyOptionsBody = z0.Body{
	z0.String("challenge").MaxLen(64).Optional().Secret().Comment("The challenge of a login's second step (401 mfa_required), when the passkey answers it; none for a login by the passkey alone."),
}

// passkeyOptions is POST {Prefix}/login/passkey/options: the PublicKeyCredentialRequestOptionsJSON (§5.5, §5.1.9) of an authentication, the
// same for everybody but its challenge (no allowCredentials: a discoverable credential names its user), user verification required. The
// challenge is kept (its digest) for passkeyTTL, bound to the pending login the body names (its second step) or to none. A pending challenge
// that is not live is the 401 invalid_code of the second step. The route is anonymous and each answer writes a row, so it is counted per address
// first, as /authorize is (the address limit of the password routes, ten times identity.throttle.attempts within identity.throttle.window: 429
// too_many_attempts): one address keeps at most that many challenges live. The insert runs at READ COMMITTED, ONE blind statement
// (insertAuthChallenge, INSERT ... VALUES, reading no table) in a transaction of its own. Anomaly ruled out: a flood of anonymous inserts that makes
// PostgreSQL cancel other users' SERIALIZABLE writes as false pivots (each committed SERIALIZABLE insert stays tracked by SSI while an older
// transaction is open); at READ COMMITTED the insert takes no part in SSI. Its one read is the UNIQUE index passkey_challenge_digest_key,
// which PostgreSQL checks against the latest committed rows at every level: a repeated digest (32 random bytes, never) is a 23505, answered 503, never a
// second row. The ceremonies spend a challenge by its digest alone, and the digest is sent only in the answer, after the commit, so every interleaving
// of the inserts with the ceremonies is a serial run with the same answers.
// Law: Passkey.opts_commutes
func (m *Identity) passkeyOptions(w http.ResponseWriter, r *http.Request) {
	b, ok := readCapped(passkeyOptionsBody, w, r)
	if !ok {
		return
	}
	ctx, bound := r.Context(), ""
	_, perAddr, _ := m.limits(ctx)
	switch ok, retry, err := m.thr.pass(ctx, keyed{keyOf("passkey-options", m.addr(r)), perAddr}); {
	case err != nil:
		busy(w, "the options could not be made", err)
		return
	case !ok:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", retry)
		return
	}
	if pending := asString(b["challenge"]); pending != "" {
		live := false
		if shaped(pending, prefixPending) {
			if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM token t WHERE t.digest = $1 AND`+livePending+`)`, z0.DigestOf(pending), m.acct.loginMaxFailures.Get(ctx), m.idle(ctx)).Scan(&live); err != nil { // #nosec G202 -- constants only
				busy(w, "the options could not be made", err)
				return
			}
		}
		if !live {
			badCode(w)
			return
		}
		bound = z0.DigestOf(pending)
	}
	ch := randomID(32)
	// Law: Passkey.opts_commutes_run
	if err := m.readCommitted(ctx, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, insertAuthChallenge, challengeDigest(ch), bound, m.opt.rpID, passkeyTTL.Seconds())
		return e
	}); err != nil {
		busy(w, "the options could not be made", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"challenge": ch, "rpId": m.opt.rpID, "timeout": passkeyTTL.Milliseconds(), "userVerification": "required", "allowCredentials": []any{}})
}

// assertionIn is the body of login/passkey: an AuthenticationResponseJSON (§5.1, SimpleWebAuthn's startAuthentication) and, for a second
// step, the challenge of the pending login it answers.
type assertionIn struct {
	Challenge string `json:"challenge"`
	ID        string `json:"id"`
	RawID     string `json:"rawId"`
	Type      string `json:"type"`
	Response  struct {
		ClientDataJSON    string `json:"clientDataJSON"`
		AuthenticatorData string `json:"authenticatorData"`
		Signature         string `json:"signature"`
		UserHandle        string `json:"userHandle"`
	} `json:"response"`
}

// assertion is an AuthenticationResponseJSON decoded: its bytes and the challenge its client data names.
type assertion struct {
	credID, clientData, authData, sig, handle []byte
	challenge                                 string
}

// decodeAssertion decodes the members of in; ok is false for a body that is no AuthenticationResponseJSON.
func decodeAssertion(in assertionIn) (a assertion, ok bool) {
	var errs [5]error
	a.credID, errs[0] = webauthn.Base64(in.RawID)
	a.clientData, errs[1] = webauthn.Base64(in.Response.ClientDataJSON)
	a.authData, errs[2] = webauthn.Base64(in.Response.AuthenticatorData)
	a.sig, errs[3] = webauthn.Base64(in.Response.Signature)
	if in.Response.UserHandle != "" {
		a.handle, errs[4] = webauthn.Base64(in.Response.UserHandle)
	}
	var err error
	a.challenge, err = webauthn.ChallengeOf(a.clientData)
	return a, errors.Join(append(errs[:], err)...) == nil && in.Type == "public-key" && in.ID == in.RawID && len(a.credID) > 0
}

// passkeyFactor judges the assertion a in dtx, the transaction of the login it makes: its challenge, bound to bound (the pending login a second
// step answers, "" for a login by the passkey alone), is spent first whatever follows; the credential is found by its id (live: not deleted, its
// passkey not deleted and above its user's cut K, its user able to act; alone, also registered or used above that cut); userHandle is present and is that credential's user, who must be user
// when it is not "" (a second step: the password's user); §7.2 holds (the client data, rpIdHash, UP, UV, BE and BS, the signature by the stored
// key); BE is the stored one; the counter is accepted by CountOK. An accepted assertion writes the new counter and backup state and the last use.
// who is the credential's user: the user a login is ever made for. A refusal is ok false with nothing but the spent challenge written.
//
// Law: Passkey.asserts_own_user
func (m *Identity) passkeyFactor(ctx context.Context, dtx z0.Tx, a assertion, bound, user string) (who string, ok bool, err error) {
	tx := platform.SQL(dtx)
	var rp string
	var live bool
	// Law: Passkey.challenge_once_pruned
	switch e := tx.QueryRow(ctx, spendAuthChallenge, challengeDigest(a.challenge), bound).Scan(&rp, &live); {
	case errors.Is(e, pgx.ErrNoRows):
		return "", false, nil
	case e != nil:
		return "", false, e
	case !live:
		return "", false, nil
	}
	var row, passkeyID, owner, keyText string
	var count int64
	var be bool
	// Law: ResetFactors.rearm
	switch e := tx.QueryRow(ctx, selCredential, credentialDigest(a.credID), bound != "").Scan(&row, &passkeyID, &owner, &keyText, &count, &be); {
	case errors.Is(e, pgx.ErrNoRows):
		return "", false, nil
	case e != nil:
		return "", false, e
	}
	if a.handle == nil || !bytes.Equal(a.handle, userHandle(owner)) || user != "" && !strings.EqualFold(owner, user) {
		return "", false, nil
	}
	cose, err := webauthn.Base64(keyText)
	if err != nil {
		return "", false, err
	}
	key, err := webauthn.ParseKey(cose)
	if err != nil {
		return "", false, err // a stored key the verifier took once: a fault, never a refusal
	}
	ad, err := webauthn.VerifyAssertion(webauthn.Expect{Type: webauthn.TypeGet, Challenge: a.challenge, Origins: m.opt.origins, RPID: rp}, a.clientData, a.authData, a.sig, key)
	// Law: Passkey.be_immutable
	if err != nil || ad.BE != be || !webauthn.CountOK(uint32(count), ad.SignCount) { // #nosec G115 -- the column holds a uint32 the verifier wrote
		return "", false, nil
	}
	// Law: Passkey.sign_count_floor
	if _, err := tx.Exec(ctx, `UPDATE passkey_credential SET sign_count = $2 WHERE id = $1`, row, int64(ad.SignCount)); err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(ctx, passkeyUsed, passkeyID, ad.BS); err != nil {
		return "", false, err
	}
	return owner, true, nil
}

// passkeyAMR is what a passkey adds to the methods of a login: hwk and mfa (the user verified on the authenticator: a login of two factors).
// Law: Passkey.mfa_needs_uv
func passkeyAMR(first []string) []string {
	out := slices.Clone(first)
	for _, a := range []string{amrHWK, amrMFA} {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// passkeyFirst is a login by a passkey alone: the throttle of the address, then ONE Do as the module that judges the assertion (passkeyFactor)
// and calls issue with the methods hwk and mfa for the credential's user; issue asks the rows of session first. A refusal of the assertion
// commits the spent challenge and nothing else. It must stay SERIALIZABLE (a Do runs at no other level): the sign-in and a new password of the same user both write the
// passkey's row, so of two at once one runs again and sees the other. At READ COMMITTED a sign-in judged before the new password would commit its login
// after it, and nothing would end that login.
func (m *Identity) passkeyFirst(r *http.Request, a assertion, issue func(dtx z0.Tx, userID string, amr []string) error) (userID string, st loginStatus, wait time.Duration, err error) {
	ctx := r.Context()
	defer func() {
		if o := outcomes[st]; o != "" {
			m.event(r, "login", o, "user", userID, "amr", amrHWK)
		}
	}()
	ok, retry, ids, err := m.thr.attempt(ctx, "passkey", "", m.addr(r), false)
	switch {
	case err != nil:
		return "", loginBusy, 0, err
	case !ok:
		return "", loginThrottled, retry, nil
	}
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
		userID = ""
		who, ok, e := m.passkeyFactor(ctx, dtx, a, "", "")
		if e != nil || !ok {
			return e
		}
		userID = who
		return issue(dtx, who, passkeyAMR(nil))
	})
	switch {
	case errors.Is(err, errSessionRefused):
		return userID, loginForbidden, 0, nil
	case errors.Is(err, errCannotAct), err == nil && userID == "":
		return "", loginRefused, 0, nil
	case err != nil:
		return "", loginBusy, 0, err
	}
	m.thr.forgive(ctx, ids)
	return userID, loginOK, 0, nil
}

// passkeyAuth judges the assertion a and calls issue for its user, the one path of a passkey's sign-in (the API's and the provider's pages): with
// pending "" a login by the passkey alone ([Identity.passkeyFirst]), else the second step of that pending login ([Identity.secondStep]: the passkey must be
// the password user's own, and the methods are the first factor's with hwk and mfa).
func (m *Identity) passkeyAuth(r *http.Request, a assertion, pending string, issue func(dtx z0.Tx, userID string, amr []string) error) (userID string, st loginStatus, wait time.Duration, err error) {
	if pending == "" {
		return m.passkeyFirst(r, a, issue)
	}
	bound := z0.DigestOf(pending)
	return m.secondStep(r, pending, "passkey", func(ctx context.Context, dtx z0.Tx, userID string) (judged, error) {
		_, ok, e := m.passkeyFactor(ctx, dtx, a, bound, userID)
		return judged{ok: ok}, e
	}, passkeyAMR, issue)
}

// passkeyLogin is POST {Prefix}/login/passkey: an AuthenticationResponseJSON of the options of login/passkey/options, answered with the tokens
// of a login (hwk and mfa). With challenge, the pending login of a password's first step, it is that login's second step: the passkey must be the
// password user's own, and the login's methods are the first factor's with hwk and mfa. Every refusal of the passkey is the same 401
// invalid_passkey; a second step that is not live is 401 invalid_code.
func (m *Identity) passkeyLogin(w http.ResponseWriter, r *http.Request) {
	var in assertionIn
	if !readCeremony(w, r, &in) {
		return
	}
	a, ok := decodeAssertion(in)
	if !ok {
		problem(w, http.StatusBadRequest, "invalid_record", "the body is not an AuthenticationResponseJSON", 0)
		return
	}
	fam := newUUID()
	var p pair
	_, st, wait, err := m.passkeyAuth(r, a, in.Challenge, m.pairWriter(fam, &p))
	switch st {
	case loginOK:
		writeJSON(w, http.StatusOK, p.json())
	case loginThrottled:
		problem(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts: try again later", wait)
	case loginBusy:
		busy(w, "the passkey could not be judged", err)
	case loginForbidden:
		problem(w, http.StatusForbidden, "forbidden", "the rules of this application do not let this login in", 0)
	default:
		problem(w, http.StatusUnauthorized, "invalid_passkey", "the passkey is not accepted; after a password reset or change, sign in with the new password first, then the passkey", 0)
	}
}

// passkeySubmit is POST /login/passkey (second false) and POST /mfa/passkey (second true) of the provider: the passkey ceremony of the login page,
// as the first factor (no user is named before it) or as the second step of a password login (the form's challenge), through the same
// judge, throttle and session question as the API's POST {Prefix}/login/passkey ([Identity.passkeyAuth]). The form is the page's own (the CSRF
// token, the request) and carries credential, the AuthenticationResponseJSON the page's script ([passkeyScript]) made from the options of
// POST {Prefix}/login/passkey/options. A success makes the browser session and goes on as a password's does; a refusal shows the page again (401).
func (m *Identity) passkeySubmit(second bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, areqd, ok := m.postedRequest(w, r)
		if !ok {
			return
		}
		name, pending := "login", ""
		if second {
			name, pending = "mfa", r.PostFormValue("challenge")
		}
		user, st, wait, err := "", loginRefused, time.Duration(0), error(nil)
		write, set := m.newBrowser(r)
		var in assertionIn
		if json.Unmarshal([]byte(r.PostFormValue("credential")), &in) == nil && (!second || pending != "") { // the second step's form names its login
			if a, decoded := decodeAssertion(in); decoded {
				user, st, wait, err = m.passkeyAuth(r, a, pending, write)
			}
		}
		switch st {
		case loginOK:
			set(w)
			m.signedIn(w, r, areqd, id, user)
		case loginThrottled:
			w.Header().Set("Retry-After", retryAfter(wait))
			m.errorPage(w, http.StatusTooManyRequests, "too many attempts: try again later")
		case loginBusy:
			m.busyPage(w, err)
		case loginForbidden:
			m.errorPage(w, http.StatusForbidden, "this application does not let you sign in")
		default:
			m.page(w, r, Page{Name: name, Status: http.StatusUnauthorized, Request: id, Challenge: pending, CSRF: csrf(w, r), Failed: true})
		}
	}
}

// passkeyRemoved tells the person a passkey of theirs was deleted, after the commit of the delete (condition 6 of the credential-write check):
// the Func of the module's handler for a person's delete of a passkey (matchOffboard). A cut's delete is told by the cut's own notice.
func (m *Identity) passkeyRemoved(ctx context.Context, e z0.Event) error {
	return z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
		var email string
		switch err := platform.SQL(dtx).QueryRow(ctx, `SELECT u.email FROM passkeys p JOIN users u ON u.id = p.user_id WHERE p.id = $1 AND p.deleted_at IS NOT NULL AND u.deleted_at IS NULL`,
			e.RecordID).Scan(&email); {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return err
		}
		return m.notice(dtx, Message{To: email, Purpose: PurposeFactorRemoved})
	})
}

// passkeyEndpoints is the Passkey Endpoints document (W3C Editor's Draft, /.well-known/passkey-endpoints) of a provider: a credential manager
// links its user to the page where a passkey is made (enroll, left out where the pages make none: [Identity.passkeysHere]) and to the account, which
// lists them (manage).
func (m *Identity) passkeyEndpoints(w http.ResponseWriter, _ *http.Request) {
	origin, _ := m.origin()
	at := map[string]string{"manage": origin + accountPath}
	if m.passkeysHere() {
		at["enroll"] = origin + accountPasskey
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(at)
}

// relatedOrigins is the document by which the domain of the RP ID lets pages of other sites use its passkeys (WebAuthn Level 3 §5.11, /.well-known/webauthn):
// the origins of [WithPasskeys] that are not on the RP ID, whatever the request says of itself, and 404 when there is none. A browser asks https://<RP ID> for
// it, so the application answers it at every host it takes requests for. It lets nobody in: a ceremony is judged by the list of the application itself.
// Law: Passkey.two_lists
func (m *Identity) relatedOrigins(w http.ResponseWriter, _ *http.Request) {
	if len(m.opt.related) == 0 {
		problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(map[string][]string{"origins": m.opt.related})
}
