// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"errors"
	"fmt"
	"testing"
)

// skipCatcher is a testing.TB that keeps the message of Skipf.
type skipCatcher struct {
	testing.TB
	msg string
}

func (*skipCatcher) Helper() {}

func (c *skipCatcher) Skipf(format string, args ...any) { c.msg = fmt.Sprintf(format, args...) }

func TestNoPostgresHidesThePassword(t *testing.T) {
	t.Setenv("Z0_REQUIRE_PG", "") //testhygiene:ok NoPostgres reads Z0_REQUIRE_PG from the process by design; this is its one test
	for dsn, want := range map[string]string{
		"host=h user=z0 password=secret dbname=d":                    "host=h user=z0 password=xxxxx dbname=d",
		"host=h password = secret dbname=d":                          "host=h password = xxxxx dbname=d",
		"host=h PASSWORD=secret dbname=d":                            "host=h PASSWORD=xxxxx dbname=d",
		`host=h password='a b' dbname=d`:                             "host=h password=xxxxx dbname=d",
		`host=h password='se\'cret x' dbname=d`:                      "host=h password=xxxxx dbname=d",
		"postgres://u:secret@h/d?sslmode=disable":                    "postgres://u:xxxxx@h/d?sslmode=disable",
		"postgres://u@h/d?password=secret&sslmode=disable":           "postgres://u@h/d?password=xxxxx&sslmode=disable",
		"postgres://u@h/d?sslmode=disable&password=secret":           "postgres://u@h/d?sslmode=disable&password=xxxxx",
		"host=h user=z0 dbname=d":                                    "host=h user=z0 dbname=d",
		"host=h password=secret sslrootcert=file:///etc/ca/root.pem": "host=h password=xxxxx sslrootcert=file:///etc/ca/root.pem",
	} {
		c := &skipCatcher{TB: t}
		NoPostgres(c, dsn, errors.New("refused"))
		if c.msg != "no PostgreSQL at "+want+": refused" {
			t.Errorf("%s\n logged %s\nwanted %s", dsn, c.msg, want)
		}
	}
}
