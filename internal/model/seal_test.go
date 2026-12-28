// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
)

var (
	kekA = bytes.Repeat([]byte{1}, KEKLen)
	kekB = bytes.Repeat([]byte{2}, KEKLen)
)

const sealID = "6f1c2b0e-8d2a-4c41-9b7e-1f0a2d3c4b5a"

// A sealed Secret opens for the code of a plugin that declares the resource, and for the app's own code on the app's
// own resource; for every other code it is left out of the record (a Digest, which no read opens, stays), and core's resources open for core's
// Hooks alone.
func TestASealedSecretOpensForItsOwnersCode(t *testing.T) {
	t.Parallel()
	fields := []Field{{Name: "a", Type: String}, {Name: "pin", Type: String, Secret: true}, {Name: "key", Type: String, Secret: true, Digest: true}}
	plugin := Resource{Name: "vault", Fields: fields, Owners: []string{"keeper", "other"}}
	app := Resource{Name: "kist", Fields: fields}
	core := Resource{Name: "approval_request", Fields: fields, Owners: []string{CoreOwner}}
	for _, c := range []struct {
		r    Resource
		by   []string
		want bool
	}{
		{plugin, []string{"keeper"}, true}, {plugin, []string{"other"}, true}, {plugin, []string{"spy"}, false}, {plugin, nil, false},
		{app, nil, true}, {app, []string{"keeper"}, false},
		{core, []string{CoreOwner}, true}, {core, nil, false}, {core, []string{"keeper"}, false},
	} {
		if got := c.r.OpenedBy(c.by); got != c.want {
			t.Errorf("%s opened by %v: %v, want %v", c.r.Name, c.by, got, c.want)
		}
	}
	rec := Record{"a": "x", "pin": "p", "key": "d"}
	cut := Unopened(plugin, rec)
	if _, has := cut["pin"]; has || cut["a"] != "x" || cut["key"] != "d" || rec["pin"] != "p" {
		t.Errorf("Unopened gives %v and leaves the record %v: want pin cut from a copy, a and the digest kept", cut, rec)
	}
	if bare := (Record{"a": "x"}); len(Unopened(plugin, bare)) != 1 {
		t.Error("a record with no Secret lost a member")
	}
}

func keysOf(t *testing.T, cur []byte, prev ...[]byte) *Keys {
	t.Helper()
	k, err := NewKeys(cur, prev...)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The stored form is the version byte, a fresh 96-bit nonce and the box, under the current key: two seals of one value differ, and each opens
// with its own address alone.
// Law: Sealed.enc_inj
func TestSealFormAndAddress(t *testing.T) {
	t.Parallel()
	k := keysOf(t, kekA)
	a, err := k.Seal("vault", "pin", sealID, []byte("1234"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := k.Seal("vault", "pin", sealID, []byte("1234"))
	raw, err := base64.StdEncoding.DecodeString(a)
	if err != nil || raw[0] != sealV1 || len(raw) != 1+12+4+16 || a == b || strings.Contains(a, "1234") {
		t.Fatalf("seal %q: a version byte, a 12-byte nonce, the box and its tag, fresh each time (other %q)", a, b)
	}
	if p, cur, err := k.Open("vault", "pin", sealID, a); err != nil || string(p) != "1234" || !cur {
		t.Fatalf("open at its own address: %q %v %v", p, cur, err)
	}
	for _, at := range [][3]string{{"vault", "pin", "6f1c2b0e-8d2a-4c41-9b7e-1f0a2d3c4b5b"}, {"vault", "code", sealID}, {"safe", "pin", sealID}} {
		var se *SealError
		if _, _, err := k.Open(at[0], at[1], at[2], a); !errors.As(err, &se) || se.Resource != at[0] || se.Field != at[1] || se.ID != at[2] {
			t.Errorf("a seal moved to %v opens, or its refusal names another address: %v", at, err)
		} else if strings.Contains(err.Error(), "1234") {
			t.Errorf("the refusal holds the value: %v", err)
		}
	}
}

// The AAD joins the names with a NUL, which no name holds (ident), so two addresses never share one: the control concat_aad_collides, a join
// with no separator, makes these pairs collide.
// Law: Sealed.enc_inj
func TestAADSeparatesAddresses(t *testing.T) {
	t.Parallel()
	pairs := [][2][3]string{
		{{"ab", "c", sealID}, {"a", "bc", sealID}},
		{{"a", "b_c", sealID}, {"a_b", "c", sealID}},
		{{"a", "b", sealID}, {"a", "b" + sealID[:1], sealID[1:]}},
	}
	for _, p := range pairs {
		if bytes.Equal(AAD(p[0][0], p[0][1], p[0][2]), AAD(p[1][0], p[1][1], p[1][2])) {
			t.Errorf("%v and %v share an AAD", p[0], p[1])
		}
	}
	for _, name := range []string{"pin\x00x", "a\x00"} {
		if ident.MatchString(name) {
			t.Errorf("the name rule takes %q, which holds a NUL", name)
		}
	}
}

// A previous key opens and the current key seals; a key that is neither opens nothing, whatever AAD it tries; no key seals nothing.
// Law: Sealed.old_kek_opens_nothing
func TestSealKeys(t *testing.T) {
	t.Parallel()
	old := keysOf(t, kekA)
	s, _ := old.Seal("vault", "pin", sealID, []byte("x"))
	rotated := keysOf(t, kekB, kekA)
	if p, cur, err := rotated.Open("vault", "pin", sealID, s); err != nil || string(p) != "x" || cur {
		t.Fatalf("a previous key opens, and is not the current one: %q %v %v", p, cur, err)
	}
	fresh, _ := rotated.Seal("vault", "pin", sealID, []byte("x"))
	if _, _, err := old.Open("vault", "pin", sealID, fresh); err == nil {
		t.Fatal("the old key alone opens what the current one sealed")
	}
	if _, _, err := keysOf(t, kekB).Open("vault", "pin", sealID, s); err == nil {
		t.Fatal("the new key alone opens what the old one sealed")
	}
	if _, err := (*Keys)(nil).Seal("vault", "pin", sealID, []byte("x")); !errors.Is(err, ErrNoKEK) {
		t.Fatalf("no key seals: %v", err)
	}
	if _, _, err := (*Keys)(nil).Open("vault", "pin", sealID, s); err == nil {
		t.Fatal("no key opens")
	}
	for _, bad := range [][]byte{nil, kekA[:31], append(bytes.Clone(kekA), 0)} {
		if _, err := NewKeys(bad); err == nil {
			t.Errorf("a key of %d bytes is taken", len(bad))
		}
		if _, err := NewKeys(kekA, bad); err == nil {
			t.Errorf("a previous key of %d bytes is taken", len(bad))
		}
	}
}

// Every seal that Seal makes has the shape that the CHECK of a sealed column asks for, whatever the value and however long; what a person, a program or
// another version wrote has not. (PostgreSQL reads the pattern as Go does, under every collation: TestTheShapeOfASealIsTheSameInEveryDatabase.)
// Law: Sealed.dump_opens_nothing
func TestEverySealHasTheShapeThatItsColumnAsksFor(t *testing.T) {
	t.Parallel()
	shape := regexp.MustCompile(sealShape)
	k := keysOf(t, kekA)
	for n := range 200 { // every length of the last group, many times over, for the nonce and the box are drawn anew each time
		if s, err := k.Seal("vault", "pin", sealID, bytes.Repeat([]byte("x"), n)); err != nil || !shape.MatchString(s) || n == 0 && len(s) != 40 {
			t.Fatalf("the seal of %d bytes is refused by its own column: %q %v", n, s, err)
		}
	}
	for _, v := range []any{"", "pin", strings.Repeat("đ", 200_000), json.Number("0"), json.Number("-12.50"), true, map[string]any{}, []any{nil}, "2026-12-28"} {
		if s, err := k.SealValue("vault", "pin", sealID, v); err != nil || !shape.MatchString(s) {
			t.Errorf("the seal of a %T is refused by its own column: %v", v, err)
		}
	}
	raw := append([]byte{sealV1}, make([]byte, 40)...)
	seal := base64.StdEncoding.EncodeToString(raw)
	if !shape.MatchString(seal) {
		t.Fatalf("%q has not the shape", seal)
	}
	for v := range 256 { // the version is all of the first byte
		if raw[0] = byte(v); shape.MatchString(base64.StdEncoding.EncodeToString(raw)) != (v == sealV1) {
			t.Errorf("version %d: want %v", v, v == sealV1)
		}
	}
	for _, s := range []string{"", "x", "sealed", "12.50", "true", "null", `{"k":1}`, "The customer pays late, ask for the money first of all", "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZDGNBV",
		seal[:36], seal[:len(seal)-1], seal + "=", seal + "\n", " " + seal, seal[:8] + "\n" + seal[8:], strings.Replace(seal, "AAAA", "AA-_", 1), strings.Replace(seal, "AAAA", "AAé", 1), DigestHex("x")} {
		if shape.MatchString(s) {
			t.Errorf("%q passes for a seal", s)
		}
	}
}

// Each column that holds seals has the one check of them, a Private resource's too, whose rule on the value itself is not asked of the seal; a digest, a
// previous one, one that a Hook sets and a plain field have none.
func TestTheSealedColumnsHaveTheirCheck(t *testing.T) {
	t.Parallel()
	fields := []Field{{Name: "n", Type: String}, {Name: "pin", Type: String, Secret: true, Pattern: `[0-9]{4}`}, {Name: "amount", Type: Int, Secret: true, Optional: true}, {Name: strings.Repeat("a", 40), Type: JSON, Secret: true, Optional: true},
		{Name: "d", Type: String, Secret: true, Digest: true, DigestPrefix: "k_", Unique: true, Optional: true, MaxLength: DigestLen}, {Name: "old", Type: String, Secret: true, Optional: true, PreviousOf: "d"},
		{Name: "h", Type: String, Secret: true, HookSet: true, Optional: true, HookDigest: true, MaxLength: DigestLen}}
	for _, private := range []bool{false, true} {
		r := Resource{Name: "vault", Plural: "vaults_of_everybody_here", Private: private, Fields: fields}
		var names []string
		for _, c := range r.Table().Checks {
			if !strings.Contains(c.Expr, sealShape) || len(c.Name) > 63 {
				t.Errorf("private %v: the check %s is %s", private, c.Name, c.Expr)
			}
			names = append(names, c.Name)
		}
		if got := strings.Join(names, " "); !strings.HasPrefix(got, "vaults_of_everybody_here_pin_sealed vaults_of_everybody_here_amount_sealed vaults_of_everybody_here_aaa") || len(names) != 3 {
			t.Errorf("private %v: the checks %q", private, got)
		}
	}
}

// A Record value goes through the seal as it is: a string, a number with its digits, a JSON document.
// Law: Sealed.rewrap_same_plain
func TestSealValueRoundTrip(t *testing.T) {
	t.Parallel()
	k := keysOf(t, kekA)
	for _, v := range []any{"pin", json.Number("12345678901234567890.5"), true, map[string]any{"a": []any{json.Number("1"), "b"}}} {
		s, err := k.SealValue("vault", "pin", sealID, v)
		if err != nil {
			t.Fatal(err)
		}
		got, err := k.OpenValue("vault", "pin", sealID, s)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := json.Marshal(v)
		b, _ := json.Marshal(got)
		if !bytes.Equal(a, b) {
			t.Errorf("%v comes back as %v", v, got)
		}
	}
}

// Only a Secret field that is no Digest and no previous digest is sealed; its column is text whatever its type, and no index may name it.
// Law: Sealed.dump_opens_nothing
func TestSealedFieldsAndTheirIndexes(t *testing.T) {
	t.Parallel()
	sealed := Field{Name: "doc", Type: JSON, Secret: true, Optional: true}
	digest := Field{Name: "digest", Type: String, Secret: true, Digest: true, DigestPrefix: "k_", Unique: true, Optional: true, MaxLength: DigestLen}
	if !sealed.Sealed() || digest.Sealed() || (Field{Name: "p", Type: String, Secret: true, PreviousOf: "digest"}).Sealed() {
		t.Fatal("a Digest or a previous digest is sealed, or a Secret is not")
	}
	if columnType(sealed) != "text" {
		t.Fatalf("the column of a sealed JSON field is %s, want text", columnType(sealed))
	}
	pin := Field{Name: "pin", Type: String, Secret: true}
	optPin := Field{Name: "pin", Type: String, Secret: true, Optional: true}
	for _, r := range []Resource{
		{Name: "vault", Plural: "vaults", Fields: []Field{{Name: "n", Type: String}, pin}, Plain: [][]string{{"pin"}}},
		{Name: "vault", Plural: "vaults", Fields: []Field{{Name: "n", Type: String}, pin}, Plain: [][]string{{"n", "pin"}}},
		{Name: "vault", Plural: "vaults", Fields: []Field{{Name: "n", Type: String}, pin}, Uniques: []Unique{{Names: []string{"n", "pin"}}}},
		{Name: "vault", Plural: "vaults", Fields: []Field{{Name: "n", Type: String}, optPin}, Uniques: []Unique{{Names: []string{"n"}, Field: "pin"}}}, // WhereNull: SQL names the column
	} {
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "sealed at rest") {
			t.Errorf("an index or a predicate on a Secret is taken: %v", err)
		}
	}
	for name, f := range map[string]Field{
		"unique":  {Name: "pin", Type: String, Secret: true, Unique: true},
		"an edge": {Name: "pin_id", Type: Ref, Target: "vault", Secret: true},
	} {
		if err := f.validateRules(); err == nil {
			t.Errorf("a Secret that is %s is taken", name)
		}
	}
}

// A Digest the Hook sets (HookDigest) is no sealed field: stored as written, a plain index may hold it; it is still cut as a Secret is.
// One with a prefix, Unique, required, or without its Pattern or length is refused.
// Law: Sealed.dump_opens_nothing
func TestADigestTheHookSetsIsNotSealed(t *testing.T) {
	t.Parallel()
	d := Field{Name: "token_hash", Type: String, Secret: true, HookSet: true, Optional: true, HookDigest: true, MaxLength: DigestLen, Pattern: DigestPattern}
	if d.Sealed() || columnType(d) == "" || d.validateRules() != nil {
		t.Fatalf("a Digest the Hook sets is sealed, or refused: %v", d.validateRules())
	}
	r := Resource{Name: "invite", Plural: "invites", Fields: []Field{{Name: "n", Type: String}, d}, Plain: [][]string{{"token_hash"}}}
	if err := r.Validate(); err != nil {
		t.Fatalf("an index on a Digest the Hook sets is refused: %v", err)
	}
	if got := Hide(r, Record{"n": "a", "token_hash": DigestHex("x")}); got["token_hash"] != nil {
		t.Error("a Digest the Hook sets is in an answer")
	}
	for name, edit := range map[string]func(*Field){
		"a prefix":     func(f *Field) { f.DigestPrefix = "k_" },
		"unique":       func(f *Field) { f.Unique = true },
		"required":     func(f *Field) { f.Optional = false },
		"no pattern":   func(f *Field) { f.Pattern = "" },
		"longer":       func(f *Field) { f.MaxLength = 100 },
		"not HookSet":  func(f *Field) { f.HookSet = false },
		"not a Secret": func(f *Field) { f.Secret = false },
		"filter":       func(f *Field) { f.Filter = true },
	} {
		f := d
		edit(&f)
		if f.validateRules() == nil {
			t.Errorf("a Digest the Hook sets with %s is taken", name)
		}
	}
}
