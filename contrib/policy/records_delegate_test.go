// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"strings"
	"testing"
)

// Delegation is data on the manager's own seat, delegate and delegate_ends, and rows that read it: no engine of its own.
func TestRecordsADelegationOnTheMembershipRow(t *testing.T) {
	const noteCols = `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"member","title":"M","source":"exists","field":"seat"},
{"key":"delegate","title":"D","source":"exists","field":"seat"},{"key":"direct","title":"D","source":"$actor","field":"direct"}]`
	const seatCols = `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"who","title":"W","source":"$actor","field":"id"},
{"key":"direct","title":"D","source":"$actor","field":"direct"},{"key":"me","title":"U","source":"record","field":"user"},
{"key":"role","title":"R","source":"record","field":"role"},{"key":"active","title":"A","source":"record","field":"active"}]`
	team := `{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"role","eq":"manager"},{"field":"active","eq":true}`
	const later, past = "2099-01-01T00:00:00Z", "2000-01-01T00:00:00Z"
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
			mona := "/seats/" + w.make("seats", `{"team_id":"A","user":"mona","active":true,"role":"manager"}`)
			bob := "/seats/" + w.make("seats", `{"team_id":"A","user":"bob","active":true,"role":"staff"}`)
			var notes []string
			for _, title := range strings.Fields("n1 n2 n3 n4 n5 n6 n7") {
				notes = append(notes, "/notes/"+w.make("notes", `{"title":"`+title+`","team_id":"A"}`))
			}
			w.rows("note",
				rowJSON("publish", "allow", `{"field":"$request.action","eq":"publish"},{"field":"$actor.direct","eq":true},{"exists":"seat","where":[`+team+`,{"field":"user","eq":{"ref":"$actor.id"}}]}`),
				rowJSON("delegate", "allow", `{"field":"$request.action","in":["publish","get","list"]},{"field":"$actor.direct","eq":true},{"exists":"seat","where":[`+team+
					`,{"field":"delegate","eq":{"ref":"$actor.id"}},{"field":"delegate_ends","gt":{"now":"0s"}}]}`),
				rowJSON("staff", "allow", `{"field":"$request.action","in":["get","list"]},{"exists":"seat","where":[{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":{"ref":"$actor.id"}}]}`))
			w.rows("seat",
				rowJSON("read", "allow", `{"field":"$request.action","in":["get","list"]}`),
				rowJSON("admin", "allow", `{"field":"$request.action","in":["create","patch"]},{"field":"$actor.id","eq":"ann"}`),
				rowJSON("self", "allow", `{"field":"$request.action","eq":"patch"},{"field":"$actor.direct","eq":true},{"field":"user","eq":{"ref":"$actor.id"}},{"field":"role","eq":"manager"},{"field":"active","eq":true}`,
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
