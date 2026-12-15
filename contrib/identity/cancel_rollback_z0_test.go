// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// A request cancelled while the transaction that issues its login is open ends it without a token and leaves no connection of the pool inside
// a transaction: the connection the rollback could not use (the context of the request is cancelled) is closed by the pool, never handed to the
// next request with its transaction open (docs/identity.md, "A cancelled request").
func TestACancelledRequestLeavesNoOpenTransactionAndNoToken(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	uid, _ := r.user(t, "ann@example.com")
	r.sql(t, `DELETE FROM identity.attempt`)
	tokens := func() int { return r.count(t, `SELECT count(*) FROM identity.token WHERE actor = '`+uid+`'`) } // this test's user only: the rows of other tests do not count
	before := tokens()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inside, hold := make(chan struct{}), make(chan struct{})
	var once = make(chan struct{}, 1)
	once <- struct{}{}
	r.m.Spy(func(q z0.Request, _ z0.Principal) {
		if q.Resource != "session" {
			return
		}
		select {
		case <-once: // the first question only: the login is inside its transaction
			close(inside)
			<-hold
		default:
		}
	})
	done := make(chan error, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "POST", r.srv.URL+"/auth/login", strings.NewReader(`{"email":"ann@example.com","password":"correct horse battery"}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = res.Body.Close()
		}
		done <- err
	}()
	select {
	case <-inside:
	case <-time.After(pgtest.Patience):
		t.Fatal("the login never reached its transaction")
	}
	cancel() // the client goes away while the transaction is open
	if err := <-done; err == nil {
		t.Fatal("the cancelled request was answered")
	}
	close(hold)
	open := func() (n int) {
		_ = r.pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state LIKE 'idle in transaction%'`).Scan(&n)
		return n
	}
	for deadline := time.Now().Add(pgtest.Patience); open() != 0 && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	if n := open(); n != 0 {
		t.Errorf("%d connections left inside a transaction after the cancelled request", n)
	}
	if n := tokens(); n != before {
		t.Errorf("%d token rows after a cancelled login, were %d", n, before)
	}
	r.sql(t, `DELETE FROM identity.attempt`)
	r.call(t, "POST", "/auth/login", "", `{"email":"ann@example.com","password":"correct horse battery"}`, 200, "")
}
