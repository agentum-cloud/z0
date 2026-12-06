// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// SET2 S10 (round table 61, A1): a write of the users table by this module's own SQL leaves no outbox row unless the module says so with
// z0.Wrote, so every such statement is listed here with the test that shows its event. A statement that is not listed fails this test: add
// the call of z0.Wrote and its event test, then the line. A line whose test is "" is a statement with no event test (the sweep logs it).
var usersWrites = map[string]string{
	"users.go INSERT":        "TestCreateUserEvent",                 // insertUser: CreateUser (signupSQL in otp.go is the sign-up's)
	"users.go UPDATE":        "TestVerifyEvent",                     // markVerified: verify and reset
	"otp.go INSERT":          "TestSignupEvent",                     // signupSQL: signup; TestSignupMatchPanicSameAnswer compares a new and a taken address
	"verify.go UPDATE":       "TestEmailChangeEvent",                // the change of address
	"users_events.go UPDATE": "TestMFAConfirmEvent",                 // markFactor: a factor confirmed (/mfa and the forced enrolment: TestForcedEnrolEvent) and removed (TestMFARemoveEvent)
	"mfa.go UPDATE":          "TestResetSecondFactorClearsTheField", // ResetSecondFactor: no app, no event
}

var usersWrite = regexp.MustCompile(`(?is)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+(?:public\.)?"?users\b`)

func TestEveryUsersWriteHasItsEventTest(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	tests := ""
	found := map[string]int{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(f, "_test.go") {
			tests += string(b)
			continue
		}
		for _, m := range usersWrite.FindAllStringSubmatch(string(b), -1) {
			verb := strings.ToUpper(strings.Fields(m[1])[0])
			found[f+" "+verb]++
		}
	}
	for site, n := range found {
		want, listed := usersWrites[site]
		switch {
		case !listed:
			t.Errorf("%s: %d write(s) of the users table with no line in usersWrites: give the write its z0.Wrote and an event test", site, n)
		case want == "":
			t.Logf("%s: no event test yet (S11)", site)
		case !strings.Contains(tests, "func "+want+"("):
			t.Errorf("%s: the event test %s does not exist", site, want)
		}
	}
	for site := range usersWrites {
		if found[site] == 0 {
			t.Errorf("%s is listed and has no write of the users table any more: drop the line", site)
		}
	}
}
