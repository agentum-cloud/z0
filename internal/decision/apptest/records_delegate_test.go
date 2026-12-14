// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"strings"
	"testing"
)

// Delegation is data on the manager's own seat, delegate and delegate_ends, and rows that read it: no engine of its own.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestRecordsADelegationOnTheMembershipRow(t *testing.T) {
	team := `{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"role","eq":"manager"},{"field":"active","eq":true}`
	const later, past = "2099-01-01T00:00:00Z", "2000-01-01T00:00:00Z"
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			mona := "/seats/" + w.make("seats", `{"team_id":"A","user":"mona","active":true,"role":"manager"}`)
			bob := "/seats/" + w.make("seats", `{"team_id":"A","user":"bob","active":true,"role":"staff"}`)
			var notes []string
			for _, title := range strings.Fields("n1 n2 n3 n4 n5 n6 n7") {
				notes = append(notes, "/notes/"+w.make("notes", `{"title":"`+title+`","team_id":"A"}`))
			}
			w.rows("note",
				RowJSON("publish", "allow", `{"field":"$request.action","eq":"publish"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"exists":"seat","where":[`+team+`,{"field":"user","eq":{"ref":"$actor.id"}}]}`),
				RowJSON("delegate", "allow", `{"field":"$request.action","in":["publish","get","list"]},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"exists":"seat","where":[`+team+
					`,{"field":"delegate","eq":{"ref":"$actor.id"}},{"field":"delegate_ends","gt":{"now":"0s"}}]}`),
				RowJSON("staff", "allow", `{"field":"$request.action","in":["get","list"]},{"exists":"seat","where":[{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":{"ref":"$actor.id"}}]}`))
			w.rows("seat",
				RowJSON("read", "allow", `{"field":"$request.action","in":["get","list"]}`),
				RowJSON("admin", "allow", `{"field":"$request.action","in":["create","patch"]},{"field":"$actor.id","eq":"ann"}`),
				RowJSON("self", "allow", `{"field":"$request.action","eq":"patch"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"field":"user","eq":{"ref":"$actor.id"}},{"field":"role","eq":"manager"},{"field":"active","eq":true}`,
					`"fields":["delegate","delegate_ends"]`))
			n := 0
			publish := func(tok string, want ...int) {
				t.Helper()
				code := w.write(tok, "POST", notes[n]+"/publish", "")
				for _, c := range want {
					if code == c {
						if code == 200 {
							n++ // a published note is published once
						}
						return
					}
				}
				t.Fatalf("%s publishes note %d: %d, want %v", tok, n+1, code, want)
			}
			patch := func(tok, seat, body string, want int) {
				t.Helper()
				if code := w.write(tok, "PATCH", seat, body); code != want {
					t.Fatalf("%s patches %s with %s: %d, want %d", tok, seat, body, code, want)
				}
			}
			to := func(who, ends string) string { return `{"delegate":"` + who + `","delegate_ends":"` + ends + `"}` }

			publish("bob", 403) // he is of the team, not a manager and not a delegate
			patch("viabot", mona, to("bob", later), 403)
			patch("mona", mona, `{"role":"staff"}`, 403)
			patch("mona", bob, to("bob", later), 403)
			patch("bob", mona, to("bob", later), 403)
			patch("bob", bob, to("bob", later), 403)
			publish("bob", 403)
			publish("mona", 200)

			patch("mona", mona, to("bob", later), 200)
			publish("bob", 200)
			patch("mona", mona, to("bob", past), 200)
			publish("bob", 403)

			patch("mona", mona, to("bob", later), 200)
			patch("ann", mona, `{"role":"staff"}`, 200) // delegate_ends is still in the future
			publish("bob", 403)
			patch("ann", mona, `{"role":"manager","active":false}`, 200)
			publish("bob", 403)
			patch("ann", mona, `{"active":true}`, 200) // the control: it was the role and the seat that closed it
			publish("bob", 200)
		})
	}
}
