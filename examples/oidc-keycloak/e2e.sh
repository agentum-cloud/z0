#!/usr/bin/env bash
# Copyright 2026 Agentum Cloud, LLC
# SPDX-License-Identifier: Apache-2.0

# e2e.sh: starts Keycloak (docker compose, project z0-keycloak-example) and the app, checks what a z0 resource server does with the tokens of
# a real IdP, prints PASS or FAIL for each line, and removes both (also on a failure). Needs docker, go, curl and python3.
# APP_PORT (default 8181) is the port of the app; its address is the audience that realm.json puts in the tokens.
set -euo pipefail
cd "$(dirname "$0")"

PORT=${APP_PORT:-8181}
export Z0_RESOURCE="http://localhost:$PORT"
KC=http://localhost:8180
ISSUER=$KC/realms/z0
COMPOSE="docker compose -p z0-keycloak-example"
# one run at a time: the project name and the ports are fixed, and a second run would tear the first one's Keycloak down (the lock is a
# directory: mkdir is atomic, and bash 3.2 of macOS has no flock). It comes before the trap, so a refused run cleans nothing of another.
LOCK=${TMPDIR:-/tmp}/z0-keycloak-example.lock
mkdir "$LOCK" 2>/dev/null || { echo "another e2e.sh runs (or remove $LOCK)"; exit 2; }
DIR=$(mktemp -d) # the binary of the app and the logs: outside the tree
APP_PID=""
FAILS=0
H=$DIR/headers B=$DIR/body

cleanup() {
	[ -z "$APP_PID" ] || kill "$APP_PID" 2>/dev/null || true
	$COMPOSE down -v >/dev/null 2>&1 || true
	rm -rf "$DIR"
	rmdir "$LOCK" 2>/dev/null || true
}
trap cleanup EXIT
die() { echo "FAIL  $1" >&2; echo "e2e: stopped, the checks after this one did not run" >&2; exit 1; } # stderr: it may run in a $(...)

pass() { echo "PASS  $1"; }
fail() { echo "FAIL  $1${2:+ ($2)}"; FAILS=$((FAILS + 1)); }
# is LABEL ACTUAL WANT
is() { if [ "$2" = "$3" ]; then pass "$1"; else fail "$1" "got '$2', want '$3'"; fi; }
# has LABEL TEXT NEEDLE
has() { case "$2" in *"$3"*) pass "$1" ;; *) fail "$1" "'$2' lacks '$3'" ;; esac; }
py() { python3 -I -c "$@"; }
# jget KEY: the top-level member KEY of the JSON on stdin; jlen KEY: the length of the array KEY
jget() { py 'import sys,json; print(json.load(sys.stdin).get(sys.argv[1], ""))' "$1"; }
jlen() { py 'import sys,json; print(len(json.load(sys.stdin).get(sys.argv[1], [])))' "$1"; }
# claim TOKEN NAME: a claim of the payload of a JWT (not verified: only for the script's own assertions)
claim() { py 'import sys,json,base64; p=sys.argv[1].split(".")[1]; print(json.loads(base64.urlsafe_b64decode(p+"="*(-len(p)%4))).get(sys.argv[2], ""))' "$1" "$2"; }
# token USER CLIENT SCOPES: an access token by the password grant (DEV ONLY: never in production)
token() {
	local t
	t=$(curl -s -d grant_type=password -d client_id="$2" -d username="$1" -d password="$1" --data-urlencode "scope=$3" "$ISSUER/protocol/openid-connect/token" | jget access_token)
	[ -n "$t" ] || die "Keycloak gave no token for $1 ($2)" # an empty token would be sent as no token at all
	echo "$t"
}
# call METHOD PATH TOKEN [BODY [VERSION]]: sets STATUS, HDR (the WWW-Authenticate header) and leaves the body in $B
call() {
	local args=(-s -o "$B" -D "$H" -w '%{http_code}' -X "$1" "$Z0_RESOURCE$2")
	[ "${3-x}" != "" ] || die "call $1 $2: an empty token (a script bug)" # no token at all is call METHOD PATH with no third argument
	[ $# -lt 3 ] || args+=(-H "Authorization: Bearer $3")
	[ -z "${4:-}" ] || args+=(-H 'Content-Type: application/json' -d "$4")
	[ -z "${5:-}" ] || args+=(-H "If-Match: \"$5\"")
	STATUS=$(curl "${args[@]}" || true)
	HDR=$(grep -i '^www-authenticate:' "$H" | tr -d '\r' | cut -d' ' -f2- || true)
}
# owner_opens TOKEN: puts every rule of testdata/rules.json in force, by the requests of an owner: the rule, a version of it, and the version in force
owner_opens() {
	local n i rule version
	n=$(py 'import json; print(len(json.load(open("testdata/rules.json"))))')
	for ((i = 0; i < n; i++)); do
		call POST /decisions "$1" "$(py 'import sys,json; r=json.load(open("testdata/rules.json"))[int(sys.argv[1])]; print(json.dumps({"name": r["name"], "resource": r["resource"]}))' "$i")"
		[ "$STATUS" = 201 ] || return 1
		rule=$(jget id <"$B")
		call POST /decision_versions "$1" "$(py 'import sys,json; r=json.load(open("testdata/rules.json"))[int(sys.argv[1])]; print(json.dumps({"decision_id": sys.argv[2], "table": r["table"]}))' "$i" "$rule")"
		[ "$STATUS" = 201 ] || return 1
		version=$(jget id <"$B")
		call GET "/decisions/$rule" "$1"
		call POST "/decisions/$rule/activate" "$1" "{\"active_version_id\":\"$version\"}" "$(jget version <"$B")"
		[ "$STATUS" = 200 ] || return 1
	done
}
mcp() { # MCP TOKEN JSON: one JSON-RPC request to /mcp (a stateless endpoint: no session)
	local args=(-s -o "$B" -D "$H" -w '%{http_code}' -X POST "$Z0_RESOURCE/mcp" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d "$2")
	[ "$1" = none ] || args+=(-H "Authorization: Bearer $1") # "none": no token at all; an empty one is a bug of the script
	STATUS=$(curl "${args[@]}" || true)
	HDR=$(grep -i '^www-authenticate:' "$H" | tr -d '\r' | cut -d' ' -f2- || true)
}
# mcp_text: the text of the first content item of the result, in the event stream or the JSON of $B
mcp_text() { py 'import sys,json; b=sys.stdin.read(); d=[l[6:] for l in b.splitlines() if l.startswith("data: ")]; print(json.loads(d[0] if d else b)["result"]["content"][0]["text"])' <"$B"; }
wait_for() { # WAIT_FOR URL SECONDS
	for _ in $(seq 1 "$2"); do curl -sf -o /dev/null "$1" && return 0; sleep 1; done
	return 1
}
kc_up() { # the port of a stopped container is sometimes held for a moment: try up again
	for _ in 1 2 3 4 5; do $COMPOSE up -d >"$DIR/up.log" 2>&1 && break; sleep 3; done
	wait_for "$ISSUER/.well-known/openid-configuration" 120 || { echo "Keycloak did not come up"; tail -n 5 "$DIR/up.log"; exit 1; }
}

(exec 3<>/dev/tcp/127.0.0.1/"$PORT") 2>/dev/null && { echo "port $PORT is taken: run APP_PORT=<free port> ./e2e.sh"; exit 2; }
(exec 3<>/dev/tcp/127.0.0.1/8180) 2>/dev/null && { echo "port 8180 is taken (a Keycloak left over? docker compose -p z0-keycloak-example down -v)"; exit 2; }

echo "== start: Keycloak (realm z0 imported) and the app at $Z0_RESOURCE"
$COMPOSE down -v >/dev/null 2>&1 || true
kc_up
go build -o "$DIR/app" .
Z0_OWNER=00000000-0000-4000-8000-0000000a11ce Z0_LISTEN=127.0.0.1:$PORT "$DIR/app" >"$DIR/app.log" 2>&1 &
APP_PID=$!
wait_for "$Z0_RESOURCE/healthz" 30 || { echo "the app did not come up"; tail -n 20 "$DIR/app.log"; exit 1; }

ALICE=$(token alice z0-cli "orders:read orders:write")
call GET /orders "$ALICE"
is "a new app is closed, to its owner too: GET /orders 403" "$STATUS" 403
# alice is the owner (Z0_OWNER; realm.json fixes the user ids), and asks for the scopes of what an owner does
if owner_opens "$(token alice z0-cli "decisions:list decisions:read decisions:create decisions:activate decision_versions:create")"; then pass "the owner puts the rules in force"; else die "the owner puts the rules in force: $STATUS $(cat "$B")"; fi
# the app's data: alice writes the memberships through the API
for m in "$(claim "$ALICE" sub) acme" "00000000-0000-4000-8000-000000000b0b acme" "00000000-0000-4000-8000-0000000ca201 beta"; do
	call POST /memberships "$ALICE" "{\"user_id\":\"${m% *}\",\"org\":\"${m#* }\"}"
	is "the owner adds the membership $m: 201" "$STATUS" 201
done
SHORT=$(token carol z0-short "orders:read"); SHORT_AT=$(date +%s) # lives 5 s: checked at the end
call GET /orders "$SHORT"
is "the 5 s token verifies while it lives: GET /orders 200" "$STATUS" 200
BOB=$(token bob z0-cli "orders:read orders:write") # asks for both, is granted read
CAROL=$(token carol z0-cli "orders:read orders:write")
OTHER=$(token alice z0-other "orders:read") # a token of another API: aud is account
ASUB=$(claim "$ALICE" sub)
is "the access token of Keycloak is a JWT (header typ)" "$(py 'import sys,json,base64; p=sys.argv[1].split(".")[0]; print(json.loads(base64.urlsafe_b64decode(p+"="*(-len(p)%4)))["typ"])' "$ALICE")" "JWT"
is "alice's scope claim (order does not matter)" "$(claim "$ALICE" scope | tr ' ' '\n' | grep -E '^orders:(read|write)$' | sort | tr '\n' ' ')" "orders:read orders:write "
is "bob asked for both scopes and was granted read only" "$(claim "$BOB" scope | tr ' ' '\n' | grep -E '^orders:(read|write)$' | tr '\n' ' ')" "orders:read "

echo "== a. no token"
call GET /orders
is "GET /orders without a token: 401" "$STATUS" 401
has "  WWW-Authenticate names the metadata document" "$HDR" "Bearer resource_metadata=\"$Z0_RESOURCE/.well-known/oauth-protected-resource\""

echo "== b. protected resource metadata (RFC 9728)"
for p in /.well-known/oauth-protected-resource /.well-known/oauth-protected-resource/mcp; do
	call GET "$p"
	is "GET $p: 200" "$STATUS" 200
	has "  it names the Keycloak issuer" "$(cat "$B")" "\"$ISSUER\""
done

echo "== c. alice (acme, orders:read and orders:write)"
call POST /orders "$ALICE" '{"number":"A-1","org":"acme"}'
is "POST /orders: 201" "$STATUS" 201
AID=$(jget id <"$B"); [ -n "$AID" ] || die "alice's POST gave no id: $(cat "$B")"; is "  created_by is the sub of alice's token" "$(jget created_by <"$B")" "$ASUB"
call GET /orders "$ALICE"
is "GET /orders: 200 and it lists the order" "$STATUS $(jlen items <"$B")" "200 1"
call POST /orders "$ALICE" '{"number":"B-1","org":"beta"}'
is "POST of an order of another org: 403 (the scope holds for a create too)" "$STATUS" 403

echo "== d. bob (acme, orders:read only)"
call GET /orders "$BOB"
is "GET /orders: 200 and he sees alice's order (same org)" "$STATUS $(jlen items <"$B")" "200 1"
call POST /orders "$BOB" '{"number":"A-2","org":"acme"}'
is "POST /orders: 403" "$STATUS" 403
is "  no step-up challenge (a row refuses, as for any other reason)" "$HDR" ""
is "  the body code is forbidden" "$(jget code <"$B")" forbidden

echo "== e. carol (beta)"
call GET /orders "$CAROL"
is "GET /orders: 200 and no acme order" "$STATUS $(jlen items <"$B")" "200 0"
call GET "/orders/$AID" "$CAROL"
ST=$STATUS; sed "s/$AID/ID/g" "$B" >"$DIR/hidden"
call GET /orders/00000000-0000-4000-8000-000000000000 "$CAROL"
sed "s/00000000-0000-4000-8000-000000000000/ID/g" "$B" >"$DIR/absent"
is "GET of alice's order: 404 as an absent id" "$ST $STATUS" "404 404"
if cmp -s "$DIR/hidden" "$DIR/absent"; then pass "  the two bodies are the same bytes (the id apart)"; else fail "  the two bodies differ" "$(cat "$DIR/hidden") / $(cat "$DIR/absent")"; fi

echo "== f. a token for another API, a garbage token"
call GET /orders "$OTHER"
is "token with aud=account (valid signature, wrong audience): 401" "$STATUS" 401
has "  WWW-Authenticate: invalid_token" "$HDR" 'error="invalid_token"'
call GET /orders "$ALICE.tampered"
is "token with a broken signature: 401" "$STATUS" 401
call GET /orders "not-a-jwt"
is "garbage token: 401" "$STATUS" 401

echo "== h. /mcp"
mcp none '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}'
is "initialize without a token: 401" "$STATUS" 401
has "  WWW-Authenticate names the metadata of /mcp" "$HDR" "resource_metadata=\"$Z0_RESOURCE/.well-known/oauth-protected-resource/mcp\""
mcp "$OTHER" '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}'
is "initialize with a token of another audience: 401" "$STATUS" 401
mcp "$ALICE" '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}'
is "initialize with alice's token: 200" "$STATUS" 200
mcp "$ALICE" '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{"href":"/orders","control":"create","input":{"number":"M-1","org":"acme"}}}}'
is "tools/call run create as alice: 200 with the record created (201)" "$STATUS $(mcp_text | jget status)" "200 201"
call GET /orders "$ALICE"
is "  the order made through MCP has created_by = alice's sub" "$(py 'import sys,json; print([o["created_by"] for o in json.load(sys.stdin)["items"] if o["number"] == "M-1"])' <"$B")" "['$ASUB']"
mcp "$BOB" '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"run","arguments":{"href":"/orders","control":"create","input":{"number":"M-2","org":"acme"}}}}'
has "tools/call run create as bob (read only): the refusal reaches the agent" "$(mcp_text 2>/dev/null || cat "$B")" forbidden

echo "== i. Keycloak down and keys that rotate"
$COMPOSE stop >/dev/null 2>&1
call GET /orders "$ALICE"
is "Keycloak stopped, key cached: GET /orders 200" "$STATUS" 200
kc_up
ADMIN=$(curl -s -d grant_type=password -d client_id=admin-cli -d username=admin -d password=admin "$KC/realms/master/protocol/openid-connect/token" | jget access_token)
REALM_ID=$(curl -s -H "Authorization: Bearer $ADMIN" "$KC/admin/realms/z0" | jget id)
curl -s -o /dev/null -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' -X POST "$KC/admin/realms/z0/components" \
	-d "{\"name\":\"rotated\",\"providerId\":\"rsa-generated\",\"providerType\":\"org.keycloak.keys.KeyProvider\",\"parentId\":\"$REALM_ID\",\"config\":{\"priority\":[\"200\"],\"keySize\":[\"2048\"]}}"
NEW=$(token alice z0-cli "orders:read orders:write")
OLDKID=$(py 'import sys,json,base64; p=sys.argv[1].split(".")[0]; print(json.loads(base64.urlsafe_b64decode(p+"="*(-len(p)%4)))["kid"])' "$ALICE")
NEWKID=$(py 'import sys,json,base64; p=sys.argv[1].split(".")[0]; print(json.loads(base64.urlsafe_b64decode(p+"="*(-len(p)%4)))["kid"])' "$NEW")
[ "$OLDKID" != "$NEWKID" ] && pass "the realm rotated its key (new kid)" || fail "the kid did not change"
$COMPOSE stop >/dev/null 2>&1
sleep 11 # the app asks for the key set at most once per 10 s, and a token of a broken signature (f) made it ask: within the 10 s an unknown kid is a plain 401
call GET /orders "$NEW"
is "Keycloak stopped, unknown kid: 503 (never 401, never anonymous)" "$STATUS" 503
kc_up
OK=""; for _ in $(seq 1 15); do call GET /orders "$NEW"; [ "$STATUS" = 200 ] && { OK=1; break; }; sleep 2; done # the key set is asked for again once per 10 s
[ -n "$OK" ] && pass "Keycloak back: the token of the new key verifies (at most one fetch per 10 s)" || fail "the token of the new key never verified" "last status $STATUS"
call GET /orders "$ALICE"
is "  the token of the old key still verifies (both keys are published)" "$STATUS" 200

echo "== g. an expired token"
WAIT=$((SHORT_AT + 38 - $(date +%s))); [ "$WAIT" -le 0 ] || sleep "$WAIT" # 5 s of life and 30 s of skew
call GET /orders "$SHORT"
is "token that expired more than 30 s ago: 401" "$STATUS" 401
has "  WWW-Authenticate: invalid_token" "$HDR" 'error="invalid_token"'

echo
if [ "$FAILS" -eq 0 ]; then echo "e2e: all passed"; else echo "e2e: $FAILS FAILED"; echo "-- the app's log (tail)"; tail -n 8 "$DIR/app.log"; exit 1; fi
