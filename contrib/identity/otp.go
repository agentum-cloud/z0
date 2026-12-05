// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	minDigits = 6 // the bounds of identity.otp.digits: a code of any length in them is taken, so a change of the setting cuts no live code
	maxDigits = 10
)

// otpPattern and otpShape are the one text of the codes a verify takes: every length the setting allows.
var (
	otpPattern = fmt.Sprintf("^[0-9]{%d,%d}$", minDigits, maxDigits)
	otpShape   = fmt.Sprintf("a %d to %d digit code", minDigits, maxDigits)
)

const mailSlots = 64 // Sender calls in flight: a Sender that blocks drops the mails past this, it does not pile goroutines up

// The sends of a code: a pair (email, address) identity.otp.send_rate per hour (5), an email 4 times that, an address 50 per 15 minutes.
// A later send never invalidates an earlier code.
const sendEmailTimes = 4

// A challenge is what the client holds (256 bits) and the code the mail carries (identity.otp.digits). Only digests are stored: of the
// challenge, and of the challenge with the code, so a dump of the table yields neither. ttl is its life, as the setting said when it was made.
type challenge struct {
	text, code string
	id, digest []byte
	ttl        time.Duration
}

// newChallenge makes a challenge with a code of digits digits.
func newChallenge(digits int) (c challenge, err error) {
	var b [32]byte
	if _, err = rand.Read(b[:]); err != nil {
		return c, err
	}
	n, err := rand.Int(rand.Reader, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil))
	if err != nil {
		return c, err
	}
	c.text = base64.RawURLEncoding.EncodeToString(b[:])
	c.code = fmt.Sprintf("%0*d", digits, n.Int64())
	c.id, c.digest = idDigest(c.text), codeDigest(c.text, c.code)
	return c, nil
}

// challenge makes a challenge of the digits and the life the settings give now.
func (m *Module) challenge(ctx context.Context) (challenge, error) {
	c, err := newChallenge(m.acct.otpDigits.Get(ctx))
	c.ttl = m.acct.otpTTL.Get(ctx)
	return c, err
}

func idDigest(challenge string) []byte {
	d := sha256.Sum256([]byte("z0.otp.id\x00" + challenge))
	return d[:]
}

func codeDigest(challenge, code string) []byte {
	d := sha256.Sum256([]byte("z0.otp.code\x00" + challenge + "\x00" + code))
	return d[:]
}

func (c challenge) answer(w http.ResponseWriter) {
	writeJSON(w, http.StatusAccepted, map[string]any{"challenge": c.text, "expires_in": int(c.ttl / time.Second)})
}

// signupSQL is one statement whatever the address is: a new user with its password row and a verify challenge for it, or, for a taken
// key, nothing but a challenge with no user. The new user made itself: created_by is its own id, created_kind person. It returns the id of the new user and the address a taken key has (the one that is told).
const signupSQL = `
WITH n AS (SELECT gen_random_uuid() AS id)
, u AS (
  INSERT INTO users (id, version, created_at, updated_at, created_by, created_kind, email, email_key, email_verified_at)
  SELECT n.id, 1, now(), now(), n.id::text, 'person', $1, $2, NULL FROM n
  ON CONFLICT DO NOTHING
  RETURNING id)
, p AS (INSERT INTO identity.password (user_id, hash, changed_at) SELECT id, $3, now() FROM u RETURNING 1)
, o AS (INSERT INTO identity.otp (id_digest, code_digest, user_id, email, purpose, signup, expires_at)
        SELECT $4, $5, (SELECT id FROM u), $2, 'verify', EXISTS (SELECT 1 FROM u), now() + $6::float8 * interval '1 second' RETURNING 1)
SELECT (SELECT id::text FROM u), (SELECT email FROM users WHERE email_key = $2 AND deleted_at IS NULL)`

// otpSQL makes a challenge for an address, bound to the purpose: a user it is for (a live one: for a verify, an unverified one; for a
// reset, any), or none, in the same one statement. It returns the user and the address to mail, NULL for none.
const otpSQL = `
WITH u AS (SELECT id, email FROM users WHERE email_key = $3 AND deleted_at IS NULL AND disabled_at IS NULL
           AND ($4::text = 'reset' OR email_verified_at IS NULL))
INSERT INTO identity.otp (id_digest, code_digest, user_id, email, purpose, expires_at)
SELECT $1, $2, (SELECT id FROM u), $3, $4::text, now() + $5::float8 * interval '1 second'
RETURNING user_id::text, (SELECT email FROM u)`

// sendGate throttles a send of a code to the address with this key, counted before anything is made: it answers 429 or 503 itself and
// returns false then. The keys do not depend on whether the address has a user.
func (m *Module) sendGate(w http.ResponseWriter, r *http.Request, key string) bool {
	addr, pair := m.addr(r), m.acct.otpSendRate.Get(r.Context())
	_, addrLimit, _ := m.limits(r.Context())
	ok, retry, err := m.thr.pass(r.Context(),
		keyed{keyOf("send", "pair", key, addr), rule{pair, time.Hour}}, keyed{keyOf("send", "email", key), rule{sendEmailTimes * pair, time.Hour}}, keyed{keyOf("send", "addr", addr), addrLimit})
	if err == nil && !ok {
		m.event(r, "throttle", "refused", "kind", "send")
	}
	return refuse(w, ok, retry, err)
}

// locale is the Accept-Language of the request, cut so that a client cannot make the Sender carry a megabyte.
func locale(r *http.Request) string {
	l := r.Header.Get("Accept-Language")
	if len(l) > 100 {
		l = l[:100]
	}
	return l
}

// mail hands m to the Sender in a goroutine of the module, after the commit that made the challenge: the answer to the client never waits
// for it, never changes with its result, and nothing is queued (a crash loses one mail and the user asks again). An error is logged
// without the code and the address.
func (m *Module) mail(msg Message) {
	if m.cfg.Sender == nil {
		return
	}
	select {
	case m.slots <- struct{}{}:
	default:
		slog.Warn("identity: the Sender is too slow: a message was dropped", "purpose", msg.Purpose)
		return
	}
	go func() {
		defer func() { <-m.slots }()
		defer func() {
			if v := recover(); v != nil {
				slog.Error("identity: the Sender panicked", "purpose", msg.Purpose)
			}
		}()
		ctx, cancel := context.WithTimeout(m.bg, time.Minute)
		defer cancel()
		if err := m.cfg.Sender(ctx, msg); err != nil {
			slog.Warn("identity: the Sender failed", "purpose", msg.Purpose, "error", err)
		}
	}()
}

type otpBody struct {
	Email   string `json:"email"`
	Purpose string `json:"purpose"`
}

// otp is POST {Prefix}/otp: a code for a verify or a reset. It answers 202 {challenge, expires_in} for every address, known or not (a
// challenge with no user for an unknown one, and for a verify of a verified one): the same statement, the same body.
func (m *Module) otp(w http.ResponseWriter, r *http.Request) {
	var b otpBody
	if !decode(w, r, &b, "email and purpose") {
		return
	}
	if b.Purpose != PurposeVerify && b.Purpose != PurposeReset {
		problem(w, http.StatusBadRequest, "invalid_record", "the purpose must be verify or reset", 0)
		return
	}
	key, err := EmailKey(b.Email)
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid_record", "the email is not accepted", 0)
		return
	}
	if !m.sendGate(w, r, key) {
		return
	}
	ch, err := m.challenge(r.Context())
	if err != nil {
		busy(w, "no randomness", err)
		return
	}
	var uid, to *string
	err = m.serializable(r.Context(), false, func(tx pgx.Tx) error {
		uid, to = nil, nil
		return tx.QueryRow(r.Context(), otpSQL, ch.id, ch.digest, key, b.Purpose, ch.ttl.Seconds()).Scan(&uid, &to)
	})
	if err != nil {
		busy(w, "a challenge could not be made", err)
		return
	}
	if uid != nil && to != nil {
		m.mail(Message{To: *to, Purpose: b.Purpose, Code: ch.code, ExpiresIn: ch.ttl, Locale: locale(r)})
	}
	ch.answer(w)
}
