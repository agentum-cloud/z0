// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

func headersWithoutTheClock(h http.Header) string {
	c := h.Clone()
	c.Del("Date")
	c.Del("X-Request-Id")
	b, _ := json.Marshal(c)
	return string(b)
}

// Disclosure: the full answer (status, headers but Date, body with the id masked) of a hook scope refusal on a record the actor
// cannot get equals the one of an absent id, for put, patch, a move, delete, restore.
func TestAHiddenHookScopeRefusalIsTheAnswerOfAnAbsentIdByteForByte(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Coffer{}})
		const alice, bob = "n-alice|", "n-bob|"
		mk1 := func(tok, owner, mode string) string {
			_, _, b := f.call(tok, "POST", "/coffers", `{"owner":"`+owner+`","mode":"`+mode+`"}`)
			return idOf(t, b)
		}
		ops := map[string]func(tok, id string) (int, http.Header, string){
			"update": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "PUT", "/coffers/"+id, `{"owner":"n-alice","mode":"update:scope"}`, "If-Match", `"1"`)
			},
			"patch": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "PATCH", "/coffers/"+id, `{"note":"x"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
			},
			"close": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "POST", "/coffers/"+id+"/close", "", "If-Match", `"1"`)
			},
			"delete": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "DELETE", "/coffers/"+id, "", "If-Match", `"1"`)
			},
			"restore": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "POST", "/coffers/"+id+"/restore", "", "If-Match", `"2"`)
			},
		}
		for op, do := range ops {
			theirs := mk1(bob, "n-bob", op+":scope")
			mine := mk1(alice, "n-alice", op+":scope")
			if op == "restore" {
				f.call(bob, "DELETE", "/coffers/"+theirs, "", "If-Match", `"1"`)
				f.call(alice, "DELETE", "/coffers/"+mine, "", "If-Match", `"1"`)
			}
			c1, h1, b1 := do(alice, theirs)
			c0, h0, b0 := do(alice, uuid0)
			b1 = strings.ReplaceAll(b1, theirs, "X")
			b0 = strings.ReplaceAll(b0, uuid0, "X")
			if c1 != c0 || b1 != b0 || headersWithoutTheClock(h1) != headersWithoutTheClock(h0) {
				t.Errorf("%s hidden: %d %s %s\nabsent: %d %s %s", op, c1, headersWithoutTheClock(h1), b1, c0, headersWithoutTheClock(h0), b0)
			}
			c, h, b := do(alice, mine)
			wantScope(t, op+" visible", c, h, b, "coffers:update")
			t.Logf("%s: hidden=%d visible=%d %s", op, c1, c, h.Get("WWW-Authenticate"))
		}
	})
}

// Without WithAuth: the body has the scope member and no header.
func TestAHookScopeRefusalWithoutWithAuthHasNoChallengeHeader(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Coffer{}})
		req, _ := http.NewRequest("POST", ts.URL+"/coffers", strings.NewReader(`{"owner":"x","mode":"create:scope"}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var p map[string]any
		_ = json.NewDecoder(res.Body).Decode(&p)
		_ = res.Body.Close()
		if res.StatusCode != 403 || p["code"] != "insufficient_scope" || p["scope"] != "coffers:update" || res.Header.Get("WWW-Authenticate") != "" {
			t.Errorf("no auth: %d %v %v", res.StatusCode, p, res.Header)
		}
	})
}

// A batch: the errors item of a create refused for scopes.
func TestAHookScopeRefusalOfABatchCreateNamesItsItem(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Coffer{}})
		c, h, b := f.call("n-alice|", "POST", "/batch", `{"operations":[{"resource":"coffers","op":"create","body":{"owner":"n-alice"}},{"resource":"coffers","op":"create","body":{"owner":"n-alice","mode":"create:scope"}}]}`)
		wantScope(t, "batch create", c, h, b, "coffers:update")
		if !strings.Contains(b, `"index":1`) || !strings.Contains(b, `"status":403`) {
			t.Errorf("batch item: %s", b)
		}
		t.Logf("%d %s %s", c, h.Get("WWW-Authenticate"), b)
	})
}

// A closed resource (another has a policy, this one none): its hook's scope refusal on a create.
type Ajar struct{ Schema }

func (Ajar) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Ajar) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["text"] == "no" {
			return InsufficientScope("opens:x")
		}
		return nil
	}
}
func TestTheHookOfAClosedResourceAsksForScopesOnACreate(t *testing.T) {
	t.Parallel()
	f := newScoped(t, postgresApp, []Interface{Coffer{}, Ajar{}})
	c, h, b := f.call("n-alice|", "POST", "/ajars", `{"text":"no"}`)
	wantScope(t, "closed create, hook asks", c, h, b, "opens:x")
	// the hook passes: the closed resource's own refusal stands, a plain 403 that asks for no scope
	c, _, b = f.call("n-alice|", "POST", "/ajars", `{"text":"yes"}`)
	if code, scope := problemOf(b); c != 403 || code != "forbidden" || scope != "" {
		t.Errorf("closed create, hook ok: %d %s, want the plain 403 forbidden", c, b)
	}
}

// The retry: a hook whose Reader met a real 40001 and that asks for scopes anyway; the write is run again (second attempt allowed).
var (
	r18Attempts  atomic.Int32
	r18Wait      = make(chan struct{})
	r18Ready     = make(chan struct{})
	r18ReaderErr atomic.Value
)

type Turnstile struct{ Schema }

func (Turnstile) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Turnstile) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		rd := ReaderFrom(ctx)
		if rec["text"] != "t1" {
			_, err := rd.List("turn_log", 100)
			return err
		}
		n := r18Attempts.Add(1)
		if n > 1 {
			return nil // the second attempt passes
		}
		if _, err := rd.List("turn_log", 100); err != nil {
			return err
		}
		close(r18Ready)
		<-r18Wait
		if _, err := rd.List("turn_log", 100); err != nil {
			r18ReaderErr.Store(err.Error())
		}
		return InsufficientScope("gates:first")
	}
}

type TurnLog struct{ Schema }

func (TurnLog) Fields() []Field { return []Field{String("text").MaxLen(20)} }

func TestAHookScopeRefusalAfterARealSerializationFailureIsRetried(t *testing.T) {
	t.Parallel()
	// the Turnstile hook reads package globals; this is their only test, so each run makes them new (a second run closed the closed channels)
	r18Attempts.Store(0)
	r18Wait, r18Ready = make(chan struct{}), make(chan struct{})
	r18ReaderErr.Store("")
	url := writerServer(t, Turnstile{}, TurnLog{})
	batch := func(tag string) (int, string) {
		c, _, b := saleCall(t, "POST", url+"/batch", "", fmt.Sprintf(`{"operations":[{"resource":"turn_logs","op":"create","body":{"text":"%s"}},{"resource":"turnstiles","op":"create","body":{"text":"%s"}}]}`, tag, tag))
		return c, b
	}
	var wg sync.WaitGroup
	var c1 int
	var b1 string
	wg.Go(func() { c1, b1 = batch("t1") })
	select {
	case <-r18Ready:
	case <-time.After(pgtest.Patience):
		t.Fatal("t1 never reached its hook")
	}
	c2, b2 := batch("t2")
	close(r18Wait)
	wg.Wait()
	t.Logf("t2: %d %s", c2, b2)
	t.Logf("t1: %d %s; attempts %d; reader error %v", c1, b1, r18Attempts.Load(), r18ReaderErr.Load())
	if v, _ := r18ReaderErr.Load().(string); v == "" {
		t.Skip("no 40001 met by the reader")
	}
	if c1 != 200 || r18Attempts.Load() != 2 {
		t.Errorf("the refusal beat the 40001: %d %s", c1, b1)
	}
}

// An app with a Hook and no policy: the 403 the hook answers, against what /openapi.json declares.
