// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "testing"

// The writes of the start have no client that waits, so a first run that outlasts a request's two seconds and then loses to another replica
// (40001) is run again, not answered "took longer than the server allows". The first insert of the declaration sleeps 2.2 s and fails with
// 40001; the start must end running.
func TestTheDeclarationOfTheStartIsRunAgainAfterASlowFirstRun(t *testing.T) {
	t.Parallel()
	schemas := []Interface{DoNote{}, DoLine{}}
	url := scratchWithDDL(t, schemas)
	exec(t, url,
		`CREATE SEQUENCE slow_start`,
		`CREATE FUNCTION slow_start() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('slow_start') = 1 THEN PERFORM pg_sleep(2.2); RAISE EXCEPTION 'could not serialize access' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER slow_start BEFORE INSERT ON decisions FOR EACH ROW EXECUTE FUNCTION slow_start()`)
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatalf("the start after one slow 40001: %v", err)
	}
	a.Close()
}
