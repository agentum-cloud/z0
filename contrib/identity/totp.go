// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- RFC 6238 TOTP: HMAC-SHA-1 is what the authenticator apps compute; no collision resistance is needed
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strconv"
)

// TOTP (RFC 6238) over HOTP (RFC 4226).
// ponytail: SHA-1, 6 digits, a 30 s step, a 20-byte secret and a window of one step back are constants; settings when one is asked for.
const (
	totpDigits = 6
	totpPeriod = 30 // seconds
	totpBytes  = 20 // RFC 4226 R6: 160 bits
)

// totpStepSQL is the current step by the database's clock (the transaction's now()): one clock for every replica.
const totpStepSQL = `floor(extract(epoch FROM now()) / 30)::bigint`

var base32Plain = base32.StdEncoding.WithPadding(base32.NoPadding)

// hotp is RFC 4226 5.3: the dynamic truncation of HMAC-SHA-1(secret, counter), its last digits decimal digits.
func hotp(secret []byte, counter uint64, digits int) string {
	h := hmac.New(sha1.New, secret)
	_, _ = h.Write(binary.BigEndian.AppendUint64(nil, counter))
	sum := h.Sum(nil)
	v := binary.BigEndian.Uint32(sum[sum[len(sum)-1]&0x0f:]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, v%mod)
}

// totpMatch returns the step whose code is code: now, or the one before (RFC 6238 5.2, the network's delay), never a later one.
func totpMatch(secret []byte, code string, now int64) (step int64, ok bool) {
	for _, s := range [...]int64{now, now - 1} {
		if s >= 0 && subtle.ConstantTimeCompare([]byte(hotp(secret, uint64(s), totpDigits)), []byte(code)) == 1 {
			return s, true
		}
	}
	return 0, false
}

// otpauthURI is what an authenticator app reads from a QR code.
func otpauthURI(issuer, account, secret string) string {
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {strconv.Itoa(totpDigits)}, "period": {strconv.Itoa(totpPeriod)}}
	u := url.URL{Scheme: "otpauth", Host: "totp", Path: "/" + issuer + ":" + account, RawQuery: q.Encode()}
	return u.String()
}
