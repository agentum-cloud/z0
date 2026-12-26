// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/mail"
)

// purposesOf reads the constants Purpose... from the source, so that one added without a text is found.
func purposesOf(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "config.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok {
			for i, name := range v.Names {
				if strings.HasPrefix(name.Name, "Purpose") {
					found[name.Name], _ = strconv.Unquote(v.Values[i].(*ast.BasicLit).Value)
				}
			}
		}
		return true
	})
	if len(found) < 13 {
		t.Fatalf("config.go has the purposes %v, want 13 at the least", found)
	}
	return found
}

// Every purpose has a text, with pages and without. One with a code says what the code is for, how long it is good and to ignore it; any other is a
// warning, which never says "ignore" and says what to do. (An invitation has none without the page its link leads to.)
func TestEveryPurposeHasAText(t *testing.T) {
	t.Parallel()
	coded := map[string]string{PurposeVerify: "verify your email address", PurposeReset: "reset your password", PurposeChange: "change the email address", PurposeInvite: "choose a password"}
	for issuer, page := range map[string]string{"": "", "https://id.example.com/auth": "https://id.example.com/forgot"} { // the pages are at the root of the host
		m := &Identity{cfg: Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: issuer}, opt: options{appName: "Notes"}}
		text := m.MailText("web")
		for name, purpose := range purposesOf(t) {
			msg := mail.Message{ID: "1", To: "ann@example.com", Purpose: purpose}
			what, isCode := coded[purpose]
			if isCode {
				msg.Code, msg.ExpiresIn = "48151623", 9*time.Minute+59*time.Second
			}
			got, err := text(t.Context(), msg)
			if purpose == PurposeInvite && issuer == "" {
				if !errors.Is(err, mail.ErrPermanent) {
					t.Errorf("%s with no page: %v, %+v", name, err, got)
				}
				continue
			}
			if err != nil || got.Subject == "" || !strings.HasSuffix(got.Body, "\n") || !strings.Contains(got.Body, "Notes") {
				t.Errorf("%s: %v, %+v", name, err, got)
				continue
			}
			if purpose == PurposeInvite {
				if !strings.Contains(got.Body, "The link is good until ") || !strings.HasSuffix(got.Body, "ignore this message.\n") {
					t.Errorf("%s: %s", name, got.Body)
				}
				continue
			}
			if isCode {
				if !strings.Contains(got.Body, "Your code to "+what) || !strings.Contains(got.Body, "Notes: 48151623\n") && !strings.Contains(got.Body, "to this one: 48151623\n") ||
					!strings.Contains(got.Body, "good for 9 minutes.") || !strings.HasSuffix(got.Body, ignoreIt) {
					t.Errorf("%s: %s", name, got.Body)
				}
			} else if strings.Contains(strings.ToLower(got.Subject+got.Body), "ignore") || !regexp.MustCompile(`If (it was not you|you did not ask them)`).MatchString(got.Body) {
				t.Errorf("%s is a warning that says to ignore it, or not what to do: %s", name, got.Body)
			}
			if stays := strings.Contains(got.Body, factorsStay); stays != (purpose == PurposeReset || purpose == PurposePasswordChanged) {
				t.Errorf("%s says that the second factors stay: %v", name, stays)
			}
			for _, link := range regexp.MustCompile(`https?://\S+`).FindAllString(got.Body, -1) {
				if link != page {
					t.Errorf("%s with the issuer %q leads to %s", name, issuer, link)
				}
			}
			if resets := strings.Contains(got.Body, "reset your password now"); page != "" && resets != strings.Contains(got.Body, page) {
				t.Errorf("%s says to reset the password and not where: %s", name, got.Body)
			}
		}
		if _, err := text(t.Context(), mail.Message{Purpose: "digest"}); !errors.Is(err, mail.ErrPermanent) {
			t.Errorf("a purpose of the application's own: %v", err)
		}
	}
}

// The link of an invitation is made of the issuer and the client given, and escapes both of its values.
func TestTheLinkOfAnInvitationIsOfTheIssuer(t *testing.T) {
	t.Parallel()
	m := &Identity{cfg: Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}}
	msg := mail.Message{Purpose: PurposeInvite, Code: "a+b&client_id=evil", ExpiresIn: time.Hour}
	got, err := m.MailText("web shop")(context.Background(), msg)
	if err != nil || !strings.Contains(got.Body, "\nhttps://id.example.com/invitation?client_id=web+shop&token=a%2Bb%26client_id%3Devil\n") || got.Subject != "You are invited to id.example.com" {
		t.Errorf("%v: %+v", err, got)
	}
	if _, err := m.MailText("")(context.Background(), msg); !errors.Is(err, mail.ErrPermanent) {
		t.Errorf("a link with no client: %v", err)
	}
}

func TestTheTimeLeftIsNeverMoreThanIsLeft(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		10 * time.Minute: "10 minutes", 10*time.Minute - time.Second: "9 minutes", time.Minute: "1 minute", 59 * time.Second: "less than a minute", time.Hour: "1 hour", 90 * time.Minute: "90 minutes",
	} {
		if got := timeLeft(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
