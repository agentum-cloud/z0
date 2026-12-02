// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// TestMain makes the test binary the application when Z0_FORCE_APP is set: `settings force` is a command of the app's binary.
func TestMain(m *testing.M) {
	if os.Getenv("Z0_FORCE_APP") != "" {
		z0.Run([]z0.Interface{settings.Setting{}}, append(settings.Options(), z0.WithSettings(rate, fixed, limit, hosts))...)
	}
	os.Exit(m.Run())
}

// force runs `<app> settings force args...` with stdin, on the database of newPG.
func force(t *testing.T, stdin string, args ...string) (code int, out, errOut string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"settings", "force"}, args...)...)
	cmd.Env = append(os.Environ(), "Z0_FORCE_APP=1")
	cmd.Stdin = strings.NewReader(stdin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if x, ok := err.(*exec.ExitError); ok {
		code = x.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, o.String(), e.String()
}

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// logRows is every row of z0_operator_log as one text of its columns, oldest first.
func logRows(t *testing.T) []string {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	rs, err := c.Query(ctx, `SELECT concat_ws('|', actor, kind, action, key, coalesce(old_digest,'-'), coalesce(new_digest,'-'), reason, coalesce(request_id,'-')) FROM z0_operator_log ORDER BY at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var s string
		if err := rs.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// A company of one turns the switch on, cannot turn it off through the API, and the operator turns it off with the command: audited,
// the pending proposal gone, and a running app picks it up through its normal reload.
func TestTheOperatorTurnsOffTheSwitchThatTheAPICannot(t *testing.T) {
	newPG(t)
	h := newHI(t, z0.WithRequestIDHeader())
	id := h.switchOn()
	h.must(200, "ann", "PATCH", "/settings/"+id, `{"value":"false"}`) // ann proposes to turn it off
	if c, m := h.call("ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"false"}`); c == 200 {
		t.Fatalf("the only person confirmed their own proposal with the switch on: %v", m)
	}
	code, out, errOut := force(t, "", "-reason", "sole owner locked out", "settings.confirm.separate_person", "false")
	if code != 0 || !strings.Contains(out, "settings.confirm.separate_person set (was "+sha("true")[:12]+", now "+sha("false")[:12]+"), logged") {
		t.Fatalf("force: %d %q %q", code, out, errOut)
	}
	h.waitProbe("10 5 false")
	_, m := h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "proposal") != "none" || m["proposed_value"] != nil || str(m, "status") != "active" || str(m, "value") != "false" {
		t.Fatalf("the row after force: %v", m)
	}
	got := logRows(t)
	if len(got) != 1 || !strings.HasPrefix(got[0], "operator|system|settings.force|settings.confirm.separate_person|"+sha("true")+"|"+sha("false")+"|sole owner locked out|") {
		t.Fatalf("the log: %q", got)
	}
	h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.fixed","value":"7"}`) // the switch is off: an ordinary change goes on as before
}

// With the app stopped the command writes the same row, and a restart setting is read at the next start.
func TestForceWorksWithTheAppStopped(t *testing.T) {
	newPG(t)
	if code, out, errOut := force(t, "", "-reason", "ops", "shop.api.fixed", "7"); code != 0 {
		t.Fatalf("force: %d %q %q", code, out, errOut)
	}
	if code, out, _ := force(t, "", "-reason", "ops again", "shop.api.fixed", "8"); code != 0 || !strings.Contains(out, "(was "+sha("7")[:12]+", now "+sha("8")[:12]+")") {
		t.Fatalf("a second force: %d %q", code, out)
	}
	h := newHI(t, z0.WithRequestIDHeader())
	if got := h.probe(); got != "10 8 false" {
		t.Fatalf("the restart setting after the start: %q", got)
	}
	if got := logRows(t); len(got) != 2 {
		t.Fatalf("the log: %q", got)
	}
}

// A wrong setup is exit 2 and writes nothing.
func TestForceRefusesAWrongSetupAndWritesNothing(t *testing.T) {
	newPG(t)
	long := strings.Repeat("x", 501)
	for name, args := range map[string][]string{
		"no reason":     {"shop.api.fixed", "7"},
		"empty reason":  {"-reason", "  ", "shop.api.fixed", "7"},
		"long reason":   {"-reason", long, "shop.api.fixed", "7"},
		"above bounds":  {"-reason", "r", "shop.api.fixed", "101"},
		"not json":      {"-reason", "r", "shop.api.fixed", "seven"},
		"unknown key":   {"-reason", "r", "shop.api.nothing", "7"},
		"startup key":   {"-reason", "r", "z0.http.listen", `":8080"`},
		"qualified key": {"-reason", "r", "shop.api.fixed@eu", "7"},
		"one word":      {"-reason", "r", "shop.api.fixed"},
	} {
		if code, out, _ := force(t, "", args...); code != 2 || strings.Contains(out, "logged") {
			t.Errorf("%s: exit %d, %q", name, code, out)
		}
	}
	if got := logRows(t); len(got) != 0 {
		t.Fatalf("a refused force wrote the log: %q", got)
	}
	if code, _, _ := force(t, "", "-reason", "r", "shop.api.fixed", "7"); code != 0 { // the table is there and the setup right: it works
		t.Fatalf("a right force: %d", code)
	}
}

// The value of a Redacted setting is read from stdin and appears nowhere: not in the output of a good force or a refused one, not in the log, and no digest of it is kept.
func TestForceNeverShowsARedactedValue(t *testing.T) {
	newPG(t)
	code, out, errOut := force(t, `"`+secret+`"`+"\n", "-reason", "rotate", "shop.net.hosts", "-")
	if code != 0 || strings.Contains(out+errOut, secret) || strings.Contains(out+errOut, sha(`"` + secret + `"`)[:12]) {
		t.Fatalf("force: %d %q %q", code, out, errOut)
	}
	code, out, errOut = force(t, `"zzz-secret-9"`, "-reason", "bad", "shop.net.hosts", "-")
	if code != 2 || strings.Contains(out+errOut, "zzz-secret-9") || strings.Contains(out+errOut, secret) || strings.Contains(out+errOut, "one of") {
		t.Fatalf("a refused Redacted value: %d %q %q", code, out, errOut)
	}
	got := logRows(t)
	if len(got) != 1 || strings.Contains(got[0], secret) || strings.Contains(got[0], sha(`"`+secret+`"`)) || !strings.HasPrefix(got[0], "operator|system|settings.force.redacted|shop.net.hosts|-|-|rotate|") {
		t.Fatalf("the log: %q", got)
	}
}

// Two forces of one key at once both commit, one after the other: SERIALIZABLE retries the loser, the log chains their digests.
func TestTwoForcesOfOneKeyBothCommitInOrder(t *testing.T) {
	newPG(t)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, v := range []string{"5", "6"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = force(t, "", "-reason", "race "+v, "shop.api.fixed", v)
		}()
	}
	wg.Wait()
	if codes[0] != 0 || codes[1] != 0 {
		t.Fatalf("exit codes %v", codes)
	}
	got := logRows(t)
	if len(got) != 2 {
		t.Fatalf("the log: %q", got)
	}
	first, second := strings.Split(got[0], "|"), strings.Split(got[1], "|")
	if second[4] == "-" { // at is the time the command began, not its commit: the loser that retried may carry the earlier at
		first, second = second, first
	}
	if first[4] != "-" || second[4] != first[5] {
		t.Fatalf("the digests do not chain: %q", got)
	}
}

// A force and the confirm of a pending proposal of the same key, in both orders (the concurrent case is the one above: SERIALIZABLE). Force
// first: the proposal is gone, so the module keeps the row as it is and answers 200 (its old answer for a confirm that has nothing pending),
// and the log holds the value really in force before. Confirm first: the confirm lands and the log holds its value as the old one.
func TestAForceAndAConfirmOfOneKeyCommitInOrder(t *testing.T) {
	for name, forceFirst := range map[string]bool{"force first": true, "confirm first": false} {
		t.Run(name, func(t *testing.T) {
			newPG(t)
			h := newHI(t, z0.WithRequestIDHeader())
			h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50","status":"active"}`)
			_, rows := h.call("ann", "GET", "/settings", "")
			id := str(rows["items"].([]any)[0].(map[string]any), "id")
			h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"50"}`)
			h.must(200, "ann", "PATCH", "/settings/"+id, `{"value":"60"}`)
			confirm := func() map[string]any {
				return h.must(200, "ann", "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"60"}`)
			}
			doForce := func() {
				if code, out, errOut := force(t, "", "-reason", "race", "shop.api.rate", "70"); code != 0 {
					t.Fatalf("force: %d %q %q", code, out, errOut)
				}
			}
			old := sha("60")
			if forceFirst {
				doForce()
				confirm()
				old = sha("50")
			} else {
				confirm()
				doForce()
			}
			_, m := h.call("ann", "GET", "/settings/"+id, "")
			if str(m, "value") != "70" || str(m, "proposal") != "none" || str(m, "status") != "active" {
				t.Fatalf("the row after both: %v", m)
			}
			got := logRows(t)
			if len(got) != 1 {
				t.Fatalf("the log: %q", got)
			}
			if f := strings.Split(got[0], "|"); f[4] != old || f[5] != sha("70") {
				t.Fatalf("the log row %q: want old %s", got, old)
			}
		})
	}
}

// A key with no row yet, forced, is a row like any other: a reader with settings:read and no reveal lists it.
func TestAForcedNewKeyIsListedForAnOrdinaryReader(t *testing.T) {
	newPG(t)
	h := newHI(t, z0.WithRequestIDHeader())
	if code, out, errOut := force(t, "", "-reason", "ops", "shop.api.fixed", "7"); code != 0 {
		t.Fatalf("force: %d %q %q", code, out, errOut)
	}
	_, rows := h.call("ann", "GET", "/settings", "")
	items, _ := rows["items"].([]any)
	if len(items) != 1 || str(items[0].(map[string]any), "key") != "shop.api.fixed" || str(items[0].(map[string]any), "base") != "shop.api.fixed" {
		t.Fatalf("the list for a reader without reveal: %v", rows)
	}
}
