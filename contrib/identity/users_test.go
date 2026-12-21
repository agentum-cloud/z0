// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"strings"
	"testing"
)

func TestEmailKey(t *testing.T) {
	t.Parallel()
	good := map[string]string{
		"Ann@Example.COM":        "ann@example.com",
		"a.b+tag@sub.example.io": "a.b+tag@sub.example.io",
		"o'neil@example.com":     "o'neil@example.com",
	}
	for in, want := range good {
		if got, err := EmailKey(in); err != nil || got != want {
			t.Errorf("EmailKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := map[string]string{
		"empty":              "",
		"no at":              "ann.example.com",
		"two at":             "a@b@example.com",
		"no local":           "@example.com",
		"no dot":             "ann@localhost",
		"ip":                 "ann@127.0.0.1",
		"space":              "ann @example.com",
		"leading dot":        ".ann@example.com",
		"leading hyphen":     "-ann@example.com", // the pattern of mail.to refuses it, so the key must too: no change of such a user could carry a notice
		"double dot":         "a..b@example.com",
		"quote":              `"ann"@example.com`,
		"hyphen label":       "ann@-example.com",
		"empty label":        "ann@example..com",
		"hyphens 3 and 4":    "ann@ab--cd.example.com", // core's Email refuses it (IDNA): the key refuses it first
		"bad punycode":       "ann@xn--a.example.com",
		"long local":         strings.Repeat("a", 65) + "@example.com",
		"long":               "a@" + strings.Repeat("b.", 130) + "com",
		"bidi override":      "ann\u202e@example.com",
		"bidi isolate":       "ann\u2066@example.com",
		"zero width space":   "an\u200bn@example.com",
		"zero width joiner":  "an\u200dn@example.com",
		"word joiner":        "an\u2060n@example.com",
		"bom":                "\ufeffann@example.com",
		"soft hyphen":        "an\u00adn@example.com",
		"variation selector": "ann️@example.com",
		"fullwidth letter":   "ａnn@example.com",
		"fullwidth at":       "ann＠example.com",
		"fullwidth domain":   "ann@ｅxample.com",
		"dotless i":          "ınfo@example.com",
		"kelvin sign":        "Kate@example.com",
		"cyrillic a":         "аnn@example.com",
		"unicode domain":     "ann@例子.广告",
		"nul":                "ann\x00@example.com",
		"newline":            "ann\n@example.com",
		"invalid utf8":       "ann\xff@example.com",
	}
	for name, in := range bad {
		if got, err := EmailKey(in); !errors.Is(err, ErrInvalidEmail) {
			t.Errorf("%s: EmailKey(%q) = %q, %v; want ErrInvalidEmail", name, in, got, err)
		}
	}
}

func TestCreateUser(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := appCtx(m) // CreateUser writes through z0.Do: the context of the app
	u, err := m.CreateUser(ctx, "Ann@Example.com", false)
	if err != nil || u.ID == "" || u.EmailKey != "ann@example.com" || u.Email != "ann@example.com" { // core's Email keeps the address in lower case
		t.Fatalf("CreateUser: %+v %v", u, err)
	}
	if _, err := m.CreateUser(ctx, "ann@EXAMPLE.com", false); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("a taken key: %v", err)
	}
	if _, err := m.CreateUser(ctx, "ann\u202e@example.com", false); !errors.Is(err, ErrInvalidEmail) {
		t.Errorf("a bidi control: %v", err)
	}
	a, _, ok, err := m.account(ctx, "ann@example.com")
	if err != nil || !ok || a.ID != u.ID || a.EmailVerifiedAt != nil || a.DisabledAt != nil {
		t.Errorf("account: %+v %v %v", a, ok, err)
	}
	if v := u.ID[14]; v != '4' {
		t.Errorf("the id %s is not a UUID v4", u.ID)
	}
}

// TestCreateUserVerifiedBool: the verified flag is a plain bool; true stores email_verified_at, false leaves it NULL.
func TestCreateUserVerifiedBool(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := appCtx(m) // CreateUser writes through z0.Do: the context of the app
	for _, c := range []struct {
		email    string
		verified bool
	}{{"yes@example.com", true}, {"no@example.com", false}} {
		u, err := m.CreateUser(ctx, c.email, c.verified)
		if err != nil || (u.EmailVerifiedAt != nil) != c.verified {
			t.Fatalf("CreateUser(%s, %v): %+v %v", c.email, c.verified, u, err)
		}
		a, _, ok, err := m.account(ctx, c.email)
		if err != nil || !ok || (a.EmailVerifiedAt != nil) != c.verified {
			t.Errorf("stored %s: %+v %v %v", c.email, a, ok, err)
		}
	}
}
