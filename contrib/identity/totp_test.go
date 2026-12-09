// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/url"
	"testing"
)

// The secret of the vectors of RFC 4226 appendix D and RFC 6238 appendix B (SHA-1).
var rfcSecret = []byte("12345678901234567890")

func TestHOTPVectors(t *testing.T) { // RFC 4226 appendix D
	t.Parallel()
	for i, want := range []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"} {
		if got := hotp(rfcSecret, uint64(i), 6); got != want {
			t.Errorf("counter %d: %s, want %s", i, got, want)
		}
	}
}

func TestTOTPVectors(t *testing.T) { // RFC 6238 appendix B, T = floor(time / 30)
	t.Parallel()
	for _, v := range []struct {
		at   int64
		want string
	}{{59, "94287082"}, {1111111109, "07081804"}, {1111111111, "14050471"}, {1234567890, "89005924"}, {2000000000, "69279037"}, {20000000000, "65353130"}} {
		if got := hotp(rfcSecret, uint64(v.at/totpPeriod), 8); got != v.want {
			t.Errorf("time %d: %s, want %s", v.at, got, v.want)
		}
	}
}

// RFC 6238 5.2: the step of now and the one before, never an older or a later one.
func TestTOTPWindow(t *testing.T) {
	t.Parallel()
	const now = 1000
	for _, c := range []struct {
		step int64
		ok   bool
	}{{now - 2, false}, {now - 1, true}, {now, true}, {now + 1, false}} {
		got, ok := totpMatch(rfcSecret, hotp(rfcSecret, uint64(c.step), totpDigits), now)
		if ok != c.ok || ok && got != c.step {
			t.Errorf("step now%+d: %d %v", c.step-now, got, ok)
		}
	}
	for _, code := range []string{"", "12345", "1234567", "abcdef"} {
		if _, ok := totpMatch(rfcSecret, code, now); ok {
			t.Errorf("%q matches", code)
		}
	}
}

func TestOtpauthURI(t *testing.T) {
	t.Parallel()
	u, err := url.Parse(otpauthURI("id.example.com", "a b+c@example.com", "JBSWY3DP"))
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/id.example.com:a b+c@example.com" {
		t.Fatalf("%v %v", u, err)
	}
	q := u.Query()
	for k, v := range map[string]string{"secret": "JBSWY3DP", "issuer": "id.example.com", "algorithm": "SHA1", "digits": "6", "period": "30"} {
		if q.Get(k) != v {
			t.Errorf("%s = %q", k, q.Get(k))
		}
	}
}
