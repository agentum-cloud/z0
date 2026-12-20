// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/language"

	"github.com/agentum-cloud/z0"
)

const (
	minDigits = 6 // the bounds of identity.otp.digits: a code of any length in them is taken, so a change of the setting cuts no live code
	maxDigits = 10
)

// The sends of a code: a pair (email, address) identity.otp.send_rate per hour (5), an email 4 times that, an address 50 per 15 minutes.
// A later send never invalidates an earlier code.
const sendEmailTimes = 4

// A challenge is what the client holds (256 bits) and the code the mail carries (identity.otp.digits). Only digests are stored: of the
// challenge, and of the challenge with the code, so a dump of the table yields neither. ttl is its life, as the setting said when it was made.
type challenge struct {
	text, code string
	id, digest string
	ttl        time.Duration
}

// newChallenge makes a challenge with a code of digits digits. crypto/rand never fails since Go 1.24 (it crashes the program instead).
func newChallenge(digits int) (c challenge) {
	n, _ := rand.Int(rand.Reader, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil))
	c.text = randomID(32)
	c.code = fmt.Sprintf("%0*d", digits, n.Int64())
	c.id, c.digest = idDigest(c.text), codeDigest(c.text, c.code)
	return c
}

// challenge makes a challenge of the digits and the life the settings give now.
func (m *Identity) challenge(ctx context.Context) challenge {
	c := newChallenge(m.acct.otpDigits.Get(ctx))
	c.ttl = m.acct.otpTTL.Get(ctx)
	return c
}

// idDigest and codeDigest are the stored digests of a challenge and of a challenge with its code (z0.DigestOf of a labelled text).
func idDigest(challenge string) string { return z0.DigestOf("z0.otp.id\x00" + challenge) }

func codeDigest(challenge, code string) string {
	return z0.DigestOf("z0.otp.code\x00" + challenge + "\x00" + code)
}

func (c challenge) answer(w http.ResponseWriter) {
	writeJSON(w, http.StatusAccepted, map[string]any{"challenge": c.text, "expires_in": int(c.ttl / time.Second)})
}

// signupSQL is one statement whatever the address is, run after the engine's create-if-absent of the user ($1 the id of the user that has the
// key, the new one or the one that held it; $3 whether it was made): the password row of a new user and a verify challenge for it, or, for a
// taken key, nothing but a challenge with no user. A password row is made only when a password was given ($2 is not empty: a sign-up with an
// identity proof has none), and the pair of the proof ($9 issuer, $10 subject, NULL for a password) and the client the sign-up went through ($11, NULL
// without the provider) are kept with the challenge of a new user only: the pair is linked, and the client's mode asked again, when its code is verified.
// It returns the address of the user $1 (the one a taken key's message is told to); no row when $1 is no user. A row that names the new user reads,
// in the same statement, that the user can act (P1b Go-must 6); a challenge of a taken key names no user and reads nothing.
const signupSQL = `
WITH p AS (INSERT INTO password (user_id, hash, changed_at) SELECT $1::uuid, $2::text, now() WHERE $3::bool AND $2::text <> '' AND identity.can_act($1::uuid) RETURNING 1)
, o AS (INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, signup, link_issuer, link_subject, signup_client, expires_at, created_at)
        SELECT $4, $5, CASE WHEN $3::bool THEN $1::uuid END, $6, 'verify', $3::bool, CASE WHEN $3::bool THEN $9::text END, CASE WHEN $3::bool THEN $10::text END,
               CASE WHEN $3::bool THEN $11::text END, now() + $7::float8 * interval '1 second', $8
        WHERE NOT $3::bool OR identity.can_act($1::uuid) RETURNING 1)
SELECT email FROM users WHERE id = $1::uuid`

// otpSQL makes a challenge for an address, bound to the purpose: a user it is for (a live one: for a verify, an unverified one; for a
// reset, any), or none, in the same one statement. It returns the user and the address to mail, NULL for none. A verify's challenge for a user that signed up
// through a client carries the client of the sign-up's challenge (signup_client, never the pair: a resend links nobody), so that its verify asks the
// client's mode again as the sign-up's own code does; a reset is of an account that exists and carries none.
const otpSQL = `
WITH u AS (SELECT id, email FROM users WHERE email_key = $3 AND deleted_at IS NULL AND identity.can_act(id)
           AND ($4::text = 'reset' OR email_verified_at IS NULL))
INSERT INTO otp (id_digest, code_digest, user_id, email, purpose, signup_client, expires_at, created_at)
SELECT $1, $2, (SELECT id FROM u), $3, $4::text,
       CASE WHEN $4::text = 'verify' THEN (SELECT s.signup_client FROM otp s WHERE s.user_id = (SELECT id FROM u) AND s.signup_client IS NOT NULL
                                           ORDER BY s.created_at DESC LIMIT 1) END,
       now() + $5::float8 * interval '1 second', $6
RETURNING user_id::text, (SELECT email FROM u)`

// sendGate throttles a send of a code to the address with this key, counted before anything is made: it answers 429 or 503 itself and
// returns false then. The keys do not depend on whether the address has a user.
func (m *Identity) sendGate(w http.ResponseWriter, r *http.Request, key string) bool {
	addr, pair := m.addr(r), m.acct.otpSendRate.Get(r.Context())
	_, addrLimit, _ := m.limits(r.Context())
	ok, retry, err := m.thr.pass(r.Context(),
		keyed{keyOf("send", "pair", key, addr), rule{pair, time.Hour}}, keyed{keyOf("send", "email", key), rule{sendEmailTimes * pair, time.Hour}}, keyed{keyOf("send", "addr", addr), addrLimit})
	if err == nil && !ok {
		m.event(r, "throttle", "refused", "kind", "send")
	}
	return refuse(w, ok, retry, err)
}

// locale is the Accept-Language of the request as BCP 47 tags, best first, joined by commas and cut at a tag to 100 bytes: what the client wrote
// is parsed and written again, never copied, so no byte of it reaches the mail row. A header that is not a list of tags gives "", the app's own
// default.
func locale(r *http.Request) string {
	tags, _, err := language.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, t := range tags {
		s := t.String()
		if base, _ := t.Base(); base.String() == "und" || base.String() == "mul" || b.Len()+len(s)+1 > 100 { // no language, or the wildcard "*": no preference
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s)
	}
	return b.String()
}

// mailRecord is msg as the record of the resource mail.
func mailRecord(msg Message) map[string]any {
	rec := map[string]any{"to": msg.To, "purpose": msg.Purpose}
	if msg.Code != "" {
		rec["code"] = msg.Code
	}
	if msg.Locale != "" {
		rec["locale"] = msg.Locale
	}
	if msg.ExpiresIn > 0 {
		rec["expires_in"] = json.Number(strconv.FormatInt(int64(msg.ExpiresIn/time.Second), 10))
	}
	return rec
}

// notice writes msg, a notice of a change of the account that the person asked for (no code), as a record of the resource mail IN the transaction of that change, as the
// handler of tx: it is queued at the commit and never before it, so it is never lost for a busy slot or a crash, and a change that rolls back
// tells nothing. The plugin's handler delivers it with retries. No mail plugin (no setting mail.send.enabled in the app) sends nothing. A refusal
// of the rows (no row lets the module create a mail) fails the change, as the Do says, and is logged by it.
func (m *Identity) notice(tx z0.Tx, msg Message) error {
	if m.enqueue != nil {
		m.enqueue(tx.Context(), msg)
		return nil
	}
	if _, listed := z0.LookupSetting(tx.Context(), "mail.send.enabled"); !listed {
		return nil
	}
	_, err := tx.Create("mail", mailRecord(msg))
	return err
}

// tellDo runs fn in one [z0.Do] as auth, for a security write that a notice reports and that must never roll back for it (a wrong code's count
// and its lock, the cleanup of a factor reset: W5-M DH1, DL1, DL2). fn queues the notice by tell, which writes it as [Identity.notice] does, in
// the same transaction: a write that commits has its notice row and a failure before the COMMIT leaves neither (D2L1), with one commit. When
// the notice fails (a refusal of the rows, an error of its write) the Do fails with it, and fn runs once more in a Do of its own with tell
// writing nothing, so the write commits without its notice; the failure is an error in the log.
func (m *Identity) tellDo(ctx context.Context, auth z0.Authority, fn func(dtx z0.Tx, tell func(Message) error) error) error {
	var failed error
	var purpose string
	err := z0.Do(ctx, auth, func(dtx z0.Tx) error {
		failed = nil
		return fn(dtx, func(msg Message) error {
			failed, purpose = m.notice(dtx, msg), msg.Purpose
			return failed
		})
	})
	if failed == nil { // a notice that failed failed the Do (a refused or failed write ends it, whatever fn returns)
		return err
	}
	slog.Error("identity: the notice was not queued, the write it reports is kept (does a row let the handler create a mail: $request.handler = identity, create, on mail?)", "purpose", purpose, "error", failed)
	return z0.Do(ctx, auth, func(dtx z0.Tx) error { return fn(dtx, func(Message) error { return nil }) })
}

// mail writes msg, a code to an address that is not proven yet (a sign-in, a sign-up), as a record of the resource mail, as the handler itself,
// in a goroutine after the commit that made the challenge: the answer to the client never waits for it and never changes with its result (so
// its time does not tell a known address from an unknown one), and the plugin's handler delivers it with retries. A notice of a change of the
// account is not sent here: [Identity.notice] queues it in the transaction of the change. No mail plugin (no setting mail.send.enabled in the
// app) sends nothing. An error is logged without the code.
func (m *Identity) mail(ctx context.Context, msg Message) {
	if m.enqueue != nil {
		m.enqueue(ctx, msg)
		return
	}
	if _, listed := z0.LookupSetting(ctx, "mail.send.enabled"); !listed {
		return
	}
	rec := mailRecord(msg)
	select { // the goroutines in flight are bounded: a flood of requests loses a code (logged, the user asks again) and never memory
	case m.mailSlots <- struct{}{}:
	default:
		slog.Warn("identity: the mail was not queued: 64 in flight", "purpose", msg.Purpose)
		return
	}
	go func(ctx context.Context) {
		defer func() { <-m.mailSlots }()
		defer func() {
			if v := recover(); v != nil {
				slog.Error("identity: the mail was not queued: panic", "purpose", msg.Purpose)
			}
		}()
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error { _, err := tx.Create("mail", rec); return err })
		switch {
		case errors.Is(err, z0.ErrForbidden): // a wiring fault of the app, not a passing one: every mail is lost until the row is there
			slog.Error("identity: the mail was not queued: no row lets the module create a mail (add the row of contrib/mail: $request.handler = identity, create, on mail)", "purpose", msg.Purpose, "error", err)
		case err != nil:
			slog.Warn("identity: the mail was not queued", "purpose", msg.Purpose, "error", err)
		}
	}(context.WithoutCancel(ctx))
}

// otp is POST {Prefix}/otp: a code for a verify or a reset. It answers 202 {challenge, expires_in} for every address, known or not (a
// challenge with no user for an unknown one, and for a verify of a verified one): the same statement, the same body.
func (m *Identity) otp(w http.ResponseWriter, r *http.Request) {
	b, ok := otpBody.Read(w, r)
	if !ok {
		return
	}
	purpose := asString(b["purpose"])
	key, err := EmailKey(asString(b["email"]))
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid_record", "the email is not accepted", 0)
		return
	}
	if !m.sendGate(w, r, key) {
		return
	}
	ch := m.challenge(r.Context())
	var uid, to *string
	// SERIALIZABLE, never lower (FOR SHARE of the user row does not repair it): at READ COMMITTED a send for the old address, racing a change of
	// address that deletes the user's open challenges, inserts a challenge bound to the user whose code goes to the old mailbox (W6-ISO part 2, I8).
	// Law: Otp.rc_send_survives_change
	err = m.serializable(r.Context(), false, func(tx pgx.Tx) error {
		uid, to = nil, nil
		return tx.QueryRow(r.Context(), otpSQL, ch.id, ch.digest, key, purpose, ch.ttl.Seconds(), z0.At(r.Context())).Scan(&uid, &to)
	})
	if err != nil {
		busy(w, "a challenge could not be made", err)
		return
	}
	if uid != nil && to != nil {
		m.mail(r.Context(), Message{To: *to, Purpose: purpose, Code: ch.code, ExpiresIn: ch.ttl, Locale: locale(r)})
	}
	ch.answer(w)
}
