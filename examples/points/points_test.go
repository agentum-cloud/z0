// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package points_test holds docs/balances.md to what it says: the two forms of the balance, the sum of the moves and the sum that is stored, under the
// same rules and the same requests.
package points_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/points/schema"
	"github.com/agentum-cloud/z0/examples/points/stored"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// form is a way to keep a balance: the resources, the SQL beside their tables, and the input `balance` that takes the place of the one in testdata/rules.json.
type form struct {
	schemas []z0.Interface
	sql     string
	balance string
}

var forms = map[string]form{
	"summed": {schemas: []z0.Interface{schema.Card{}, schema.PointMove{}}},
	"stored": {[]z0.Interface{stored.Card{}, stored.PointMove{}}, "stored/balance.sql", "stored/balance.json"},
	"money":  {schemas: []z0.Interface{schema.Card{}, PointMove{}}},
	"kept":   {[]z0.Interface{Card{}, PointMove{}}, "stored/balance.sql", "stored/balance.json"}, // money, with its sum stored
}

// Card is a wallet with the sum of its moves, in the places of the money.
type Card struct{ schema.Card }

func (c Card) Fields() []z0.Field {
	return append(c.Card.Fields(), z0.Decimal("balance", 18, 2).Generated())
}

// PointMove is a move of money: the rules are the same.
type PointMove struct{ schema.PointMove }

func (PointMove) Fields() []z0.Field {
	return []z0.Field{z0.String("reason").MaxLen(200), z0.Decimal("points", 12, 2).Check(`{"field": "points", "ne": 0}`)}
}

func (PointMove) Edges() []z0.Edge {
	return []z0.Edge{z0.To("card", schema.Card{}).Part(), z0.To("takes_back", PointMove{}).Optional().Unique()}
}

// TestMain is the app itself when POINTS_FORM names a form: `ddl` prints its tables.
func TestMain(m *testing.M) {
	_ = os.Setenv("Z0_OWNER", "ann") // the deploy: the shop is Ann's
	if f, ok := forms[os.Getenv("POINTS_FORM")]; ok {
		z0.Run(f.schemas) // exits
	}
	os.Exit(pgtest.Run(m))
}

func file(name string) []byte {
	b, err := os.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return b
}

// rules is testdata/rules.json with the input `balance` of the form, and the rows more after those of each table.
func (f form) rules(more ...string) []byte {
	var tables []map[string]any
	if err := json.Unmarshal(file("testdata/rules.json"), &tables); err != nil {
		panic(err)
	}
	if f.balance != "" {
		tables[1]["table"].(map[string]any)["inputs"].([]any)[0] = json.RawMessage(file(f.balance))
	}
	for _, t := range tables {
		table := t["table"].(map[string]any)
		for _, row := range more {
			table["rows"] = append(table["rows"].([]any), json.RawMessage(row))
		}
	}
	b, err := json.Marshal(tables)
	if err != nil {
		panic(err)
	}
	return b
}

const aud = "https://points.test"

// verify signs in Ann, whose shop it is, Lan and Bob, who have a card, and an AI that works for each.
func verify(_ context.Context, token string) (z0.Principal, error) {
	p := z0.Principal{Actor: token, Kind: z0.KindPerson, Audience: []string{aud, aud + "/mcp"}}
	if name, ok := strings.CutSuffix(token, "-ai"); ok {
		p.Actor, p.Via, p.Kind = name, "assistant", z0.KindAgent
	}
	if p.Actor != "ann" && p.Actor != "lan" && p.Actor != "bob" {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

type shop struct {
	testing.TB
	url  string
	pool *pgxpool.Pool
}

// ddl is the tables of the app of the form f, without the SQL beside them.
func ddl(t testing.TB, f string) string {
	t.Helper()
	c := exec.Command(os.Args[0], "ddl")
	c.Env = append(os.Environ(), "POINTS_FORM="+f)
	out, err := c.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	return string(out)
}

func open(t testing.TB, f string, rows ...string) shop {
	t.Helper()
	statements := []string{ddl(t, f)}
	if forms[f].sql != "" {
		statements = append(statements, string(file(forms[f].sql)))
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, statements...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app, err := z0.New(forms[f].schemas, z0.WithPool(pool), z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := ownertest.PutInForce(app, ownertest.Bearer("ann"), forms[f].rules(rows...)); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app)
	t.Cleanup(server.Close)
	return shop{t, server.URL, pool}
}

// both runs a test on the sum of the moves and on the stored sum.
func both(t *testing.T, test func(t *testing.T, s shop), rows ...string) {
	for _, f := range []string{"summed", "stored"} {
		t.Run(f, func(t *testing.T) { t.Parallel(); test(t, open(t, f, rows...)) })
	}
}

type answer struct {
	code   int
	header http.Header
	text   string
	ID, Code, Row,
	Status, Detail string
	Balance any
	Items   []answer
}

func (a answer) refusedBy(row string) bool { return a.code == 403 && a.Row == row }

func (s shop) do(who, method, path, body string, header ...string) (a answer) {
	req, err := http.NewRequestWithContext(s.Context(), method, s.url+path, strings.NewReader(body))
	if err != nil {
		s.Error(err)
		return a
	}
	req.Header.Set("Authorization", "Bearer "+who)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.Error(err)
		return a
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &a) // (a status of a problem is a number: the string of it stays empty)
	a.code, a.header, a.text = resp.StatusCode, resp.Header, string(b)
	return a
}

func (s shop) want(code int, who, method, path, body string, header ...string) answer {
	s.Helper()
	a := s.do(who, method, path, body, header...)
	if a.code != code {
		s.Fatalf("%s: %s %s %s: %d, want %d: %s", who, method, path, body, a.code, code, a.text)
	}
	return a
}

// card is a card of who, made by the shop.
func (s shop) card(who string) string {
	s.Helper()
	return s.want(201, "ann", "POST", "/cards", `{"name":"the card of `+who+`","person":"`+who+`"}`).ID
}

func moving(card, points string, more ...string) string {
	return `{"card_id":"` + card + `","reason":"a test","points":` + points + strings.Join(more, "") + `}`
}

func takingBack(move string) string { return `,"takes_back_id":"` + move + `"` }

func (s shop) move(who, card, points string, more ...string) answer {
	return s.do(who, "POST", "/point_moves", moving(card, points, more...))
}

func (s shop) given(card, points string) string {
	s.Helper()
	return s.want(201, "ann", "POST", "/point_moves", moving(card, points)).ID
}

// settled is a move as the page says to send it: with a key of its own, and sent again with that key while the answer says that nothing was decided.
func (s shop) settled(who, card, points, key string) (a answer) {
	for end := time.Now().Add(pgtest.Patience); ; {
		a = s.do(who, "POST", "/point_moves", moving(card, points), "Idempotency-Key", key)
		if a.Code != "contention" && a.Code != "timeout" || time.Now().After(end) {
			return a
		}
	}
}

// sum is what the moves of a card add up to, which is what the card says where it says something, and never below 0.
func (s shop) sum(card string) (sum string) {
	s.Helper()
	if err := s.pool.QueryRow(s.Context(), `SELECT coalesce(sum(points), 0)::text FROM point_moves WHERE card_id = $1 AND deleted_at IS NULL`, card).Scan(&sum); err != nil {
		s.Fatal(err)
	}
	if a := s.want(200, "ann", "GET", "/cards/"+card, ""); a.Balance != nil && fmt.Sprint(a.Balance) != sum || strings.HasPrefix(sum, "-") {
		s.Errorf("the moves add up to %s, and the card is %s", sum, a.text)
	}
	return sum
}

func (s shop) has(card, sum string) {
	s.Helper()
	if got := s.sum(card); got != sum {
		s.Errorf("the card has %s, want %s", got, sum)
	}
}

// TestOfTwentySpendsAtOnceFivePass: a card that has enough for five pays five times and not once more, whether Lan spends or the till of the shop does it for
// her, and each of the others is told why.
func TestOfTwentySpendsAtOnceFivePass(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card := s.card("lan")
		s.given(card, "50")
		var got [20]answer
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() { got[i] = s.settled([]string{"ann", "lan"}[i%2], card, "-10", fmt.Sprint("sale-", i)) })
		}
		wg.Wait()
		passed := 0
		for _, a := range got {
			if a.code == 201 {
				passed++
			} else if !a.refusedBy("not-enough-points") {
				t.Errorf("one of the others: %d %s", a.code, a.text)
			}
		}
		if passed != 5 {
			t.Errorf("%d spends passed, want 5", passed)
		}
		s.has(card, "0")
	})
}

// TestAGiveAndASpendAtOnce: neither is lost. The spend passes or not, by which of the two came first.
func TestAGiveAndASpendAtOnce(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		for i := range 8 {
			card := s.card("lan")
			var give, spend answer
			var wg sync.WaitGroup
			wg.Go(func() { give = s.settled("ann", card, "10", fmt.Sprint("give-", i)) })
			wg.Go(func() { spend = s.settled("lan", card, "-10", fmt.Sprint("spend-", i)) })
			wg.Wait()
			switch {
			case give.code != 201:
				t.Errorf("the give: %d %s", give.code, give.text)
			case spend.code == 201:
				s.has(card, "0")
			case spend.refusedBy("not-enough-points"):
				s.has(card, "10")
			default:
				t.Errorf("the spend: %d %s", spend.code, spend.text)
			}
		}
	})
}

// TestASpendSentTwiceCountsOnce: with one key, one after the other and both at once. The same key with another number is refused, and a refusal is not kept.
func TestASpendSentTwiceCountsOnce(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card := s.card("lan")
		s.given(card, "100")
		first := s.want(201, "lan", "POST", "/point_moves", moving(card, "-30"), "Idempotency-Key", "sale-1")
		again := s.want(201, "lan", "POST", "/point_moves", moving(card, "-30"), "Idempotency-Key", "sale-1")
		if again.ID != first.ID || again.header.Get("Idempotent-Replayed") != "true" {
			t.Errorf("the second answer is %s, the first %s", again.text, first.text)
		}
		s.has(card, "70")
		if a := s.want(422, "lan", "POST", "/point_moves", moving(card, "-31"), "Idempotency-Key", "sale-1"); a.Code != "key_reused" {
			t.Errorf("another spend with the key: %s", a.text)
		}
		var got [4]answer
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() { got[i] = s.settled("lan", card, "-30", "sale-2") })
		}
		wg.Wait()
		for _, a := range got {
			if a.code != 201 || a.ID != got[0].ID {
				t.Errorf("one spend sent four times at once: %d %s", a.code, a.text)
			}
		}
		s.has(card, "40")
		s.want(403, "lan", "POST", "/point_moves", moving(card, "-50"), "Idempotency-Key", "sale-3")
		s.given(card, "10")
		s.want(201, "lan", "POST", "/point_moves", moving(card, "-50"), "Idempotency-Key", "sale-3")
		s.has(card, "0")
	})
}

// anything is the widest row there is: what is still refused beside it, a deny row or the resource refuses.
const anything = `{"key":"anything","then":{"effect":"allow"}}`

// TestNobodyChangesAMove: not Ann, who owns the app, not an AI, not in a batch, not a workflow (TestAWorkflowObeysTheRules), over no road, though a row
// allows them anything. A card that has a move stays too.
func TestNobodyChangesAMove(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card := s.card("lan")
		id := s.given(card, "10")
		at, gone := "/point_moves/"+id, s.given(card, "5")
		if _, err := s.pool.Exec(t.Context(), `UPDATE point_moves SET deleted_at = now() WHERE id = $1`, gone); err != nil { // no request does that
			t.Fatal(err)
		}
		for _, who := range []string{"ann", "ann-ai", "lan", "lan-ai", "bob"} {
			s.want(405, who, "PATCH", at, `{"points":1000}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
			s.want(405, who, "PUT", at, moving(card, "1000"), "If-Match", `"1"`)
			if a := s.want(403, who, "DELETE", at, "", "If-Match", `"1"`); !a.refusedBy("moves-stay") {
				t.Errorf("%s deletes: %s", who, a.text)
			}
			s.want(404, who, "POST", at+"/restore", "", "If-Match", `"1"`)
			s.want(404, who, "POST", "/point_moves/"+gone+"/restore", "", "If-Match", `"1"`)
			s.want(404, who, "POST", at+"/erase", "", "If-Match", `"1"`) // a live record is none to erase
			if a := s.do(who, "POST", "/point_moves/"+gone+"/erase", "", "If-Match", `"1"`); !a.refusedBy("moves-stay") {
				t.Errorf("%s erases: %d %s", who, a.code, a.text)
			}
			if a := s.do(who, "DELETE", "/cards/"+card, "", "If-Match", s.do(who, "GET", "/cards/"+card, "").header.Get("ETag")); a.code != 409 || a.Code != "referenced" {
				t.Errorf("%s deletes a card with its moves: %d %s", who, a.code, a.text)
			}
			for op, code := range map[string]int{
				`"op":"delete","if_match":1`:                             403,
				`"op":"restore","if_match":1`:                            400,
				`"op":"patch","if_match":1,"body":{"points":1000}`:       400,
				`"op":"update","if_match":1,"body":` + moving(card, "9"): 400,
			} {
				if a := s.do(who, "POST", "/batch", `{"operations":[{"resource":"point_moves","id":"`+id+`",`+op+`}]}`); a.code != code {
					t.Errorf("%s: %s in a batch: %d %s", who, op, a.code, a.text)
				}
			}
		}
		if a := s.want(200, "lan-ai", "POST", "/mcp", run(at, "delete", `{}`, `,"version":"1"`)); !strings.Contains(a.text, "not offered now") {
			t.Errorf("an AI deletes a move: %s", a.text)
		}
		var points, version, left int
		if err := s.pool.QueryRow(t.Context(), `SELECT points, version, (SELECT count(*) FROM point_moves) FROM point_moves WHERE id = $1`, id).Scan(&points, &version, &left); err != nil || points != 10 || version != 1 || left != 2 {
			t.Errorf("the move has %d points at version %d, %d moves (%v)", points, version, left, err)
		}
	}, anything)
}

// run is a call of the MCP tool `run`.
func run(href, control, input, more string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run","arguments":{"href":"` + href + `","control":"` + control + `","input":` + input + more + `}}}`
}

// TestAMoveIsTakenBackOnce: by the shop, whole, on the card it was made on, and while the card has the points.
func TestAMoveIsTakenBackOnce(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card, other := s.card("lan"), s.card("bob")
		wrong := s.given(card, "500")
		s.given(other, "500")
		for _, points := range []string{"-50", "-501", "500"} {
			if a := s.move("ann", card, points, takingBack(wrong)); !a.refusedBy("take-back-whole") {
				t.Errorf("%s of 500 taken back: %d %s", points, a.code, a.text)
			}
		}
		if a := s.move("ann", other, "-500", takingBack(wrong)); !a.refusedBy("take-back-whole") {
			t.Errorf("taken back from another card: %d %s", a.code, a.text)
		}
		for _, who := range []string{"lan", "lan-ai", "bob"} {
			if a := s.move(who, card, "-500", takingBack(wrong)); !a.refusedBy("shop-takes-back") {
				t.Errorf("%s takes back: %d %s", who, a.code, a.text)
			}
		}
		if a := s.move("lan", card, "-20"); a.code != 201 {
			t.Fatalf("lan spends: %d %s", a.code, a.text)
		} else if b := s.move("ann", card, "-500", takingBack(wrong)); !b.refusedBy("not-enough-points") {
			t.Errorf("points that are spent, taken back: %d %s", b.code, b.text)
		} else if b := s.move("ann", card, "20", takingBack(a.ID)); b.code != 201 {
			t.Errorf("a spend taken back: %d %s", b.code, b.text)
		}
		var got [4]answer
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() {
				for {
					if got[i] = s.move("ann", card, "-500", takingBack(wrong)); got[i].Code != "contention" && got[i].Code != "timeout" {
						return
					}
				}
			})
		}
		wg.Wait()
		once := 0
		for _, a := range got {
			if a.code == 201 {
				once++
			} else if a.Code != "unique_conflict" && !a.refusedBy("not-enough-points") {
				t.Errorf("taken back at once: %d %s", a.code, a.text)
			}
		}
		if once != 1 {
			t.Errorf("taken back %d times, want once", once)
		}
		s.has(card, "0")
		s.given(card, "500")
		if a := s.move("ann", card, "-500", takingBack(wrong)); a.code != 409 || a.Code != "unique_conflict" {
			t.Errorf("taken back twice: %d %s", a.code, a.text)
		}
		s.has(card, "500")
	})
}

// TestNobodySpendsThePointsOfAnother: nor gives points to themselves, nor learns from any answer how many the other has or was given: one text for every
// number, and for a card and a move that are none. The shop, and an AI that works for its owner, give and spend.
func TestNobodySpendsThePointsOfAnother(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card, other, none := s.card("lan"), s.card("bob"), "00000000-0000-4000-8000-000000000000"
		move, spent, others := s.given(card, "100"), s.given(card, "50"), s.given(other, "100")
		s.want(201, "lan", "POST", "/point_moves", moving(card, "-20")) // 130 are left
		for _, who := range []string{"bob", "bob-ai"} {
			asks := map[string][]answer{"spend-your-own": nil, "shop-takes-back": nil, "default": nil}
			for _, c := range []string{card, none} {
				for _, points := range []string{"-1", "-100", "-130", "-131"} {
					asks["spend-your-own"] = append(asks["spend-your-own"], s.move(who, c, points))
				}
				for _, points := range []string{"-49", "-50", "-51", "-99", "-100", "-101", "-131", "100"} {
					for _, m := range []string{move, spent, others, none} {
						asks["shop-takes-back"] = append(asks["shop-takes-back"], s.move(who, c, points, takingBack(m)))
					}
				}
				asks["default"] = append(asks["default"], s.move(who, c, "1"), s.move(who, c, "100"))
			}
			for row, answers := range asks {
				for _, a := range answers {
					if !a.refusedBy(row) || a.text != answers[0].text {
						t.Errorf("%s is told %d %s, and the first time %s; want one refusal by %s", who, a.code, a.text, answers[0].text, row)
					}
				}
			}
		}
		for _, who := range []string{"lan", "lan-ai"} {
			if a := s.move(who, card, "5"); !a.refusedBy("default") {
				t.Errorf("%s gives points: %d %s", who, a.code, a.text)
			}
			if a := s.do(who, "POST", "/cards", `{"name":"mine","person":"lan"}`); a.code != 403 {
				t.Errorf("%s makes a card: %d %s", who, a.code, a.text)
			}
			if a := s.do(who, "PATCH", "/cards/"+card, `{"person":"bob"}`, "If-Match", s.do(who, "GET", "/cards/"+card, "").header.Get("ETag"), "Content-Type", "application/merge-patch+json"); a.code != 403 {
				t.Errorf("%s gives the card away: %d %s", who, a.code, a.text)
			}
		}
		s.want(404, "bob", "GET", "/cards/"+card, "")
		s.want(404, "bob", "GET", "/point_moves/"+move, "")
		if a := s.want(200, "bob", "GET", "/point_moves?card_id="+card, ""); len(a.Items) != 0 {
			t.Errorf("bob lists %s", a.text)
		}
		if a := s.want(200, "lan", "GET", "/point_moves", ""); len(a.Items) != 3 {
			t.Errorf("lan lists %s", a.text)
		}
		s.has(card, "130")
		for _, points := range []string{"5", "-5"} {
			for _, who := range []string{"ann", "ann-ai"} {
				if a := s.move(who, card, points); a.code != 201 {
					t.Errorf("%s moves %s: %d %s", who, points, a.code, a.text)
				}
			}
		}
		if a := s.move("ann", card, "-131"); !a.refusedBy("not-enough-points") {
			t.Errorf("the till spends more than there is: %d %s", a.code, a.text)
		}
		s.has(card, "130")
	})
}

// TestTheLastPoint: exactly what the card has is spent, one more is not, and a move of nothing is none.
func TestTheLastPoint(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card := s.card("lan")
		if a := s.move("lan", card, "-1"); !a.refusedBy("not-enough-points") { // the sum of no move is 0
			t.Errorf("a spend of a new card: %d %s", a.code, a.text)
		}
		s.given(card, "100")
		if a := s.move("lan", card, "-101"); !a.refusedBy("not-enough-points") {
			t.Errorf("one more than there is: %d %s", a.code, a.text)
		}
		for _, body := range []string{`{"card_id":"` + card + `","reason":"no points"}`, moving(card, "null"), moving(card, `"-5"`), moving(card, "-0.5"),
			`{"points":-5,"reason":"no card"}`, `{"points":-5,"reason":"no card","card_id":null}`} {
			s.want(400, "lan", "POST", "/point_moves", body)
		}
		for _, zero := range []answer{s.move("lan", card, "0"), s.move("ann", card, "0"), s.move("ann", card, "0", takingBack("00000000-0000-4000-8000-000000000000"))} {
			if zero.code < 400 || zero.code > 422 {
				t.Errorf("a move of nothing: %d %s", zero.code, zero.text)
			}
		}
		if a := s.move("lan", card, "-100"); a.code != 201 {
			t.Errorf("all there is: %d %s", a.code, a.text)
		}
		s.has(card, "0")
		// two spends in one batch: the second counts the first
		s.given(card, "10")
		two := `{"operations":[{"resource":"point_moves","op":"create","body":` + moving(card, "-6") + `},{"resource":"point_moves","op":"create","body":` + moving(card, "-6") + `}]}`
		if a := s.do("lan", "POST", "/batch", two); !a.refusedBy("not-enough-points") {
			t.Errorf("two spends in a batch: %d %s", a.code, a.text)
		}
		s.has(card, "10")
	})
}

// TestAnAIObeysTheRules: the AI of Lan spends her points over /mcp, once for a key, and is told in the same words that there are not enough.
func TestAnAIObeysTheRules(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card := s.card("lan")
		s.given(card, "100")
		spend := func(points, key string) string {
			return s.want(200, "lan-ai", "POST", "/mcp", run("/point_moves", "create", moving(card, points), `,"key":"`+key+`"`)).text
		}
		for range 2 {
			if a := spend("-60", "one"); !strings.Contains(a, `\"status\":201`) {
				t.Errorf("the AI spends: %s", a)
			}
		}
		if a := spend("-60", "two"); !strings.Contains(a, `"isError":true`) || !strings.Contains(a, "not-enough-points") {
			t.Errorf("the AI spends what is not there: %s", a)
		}
		s.has(card, "40")
	})
}

// TestAWorkflowObeysTheRules: a workflow gives points once a row admits it, and though a row allows it anything it spends
// no card, takes nothing back, and deletes no move.
func TestAWorkflowObeysTheRules(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		flow := func(name, steps string) (id string) {
			t.Helper()
			id = s.want(201, "ann", "POST", "/flows", `{"name":"`+name+`"}`).ID
			version := s.want(201, "ann", "POST", "/flow_versions", `{"flow_id":"`+id+`","definition":{"trigger":{"type":"card.create","criteria":{"field":"$input.name","eq":"start `+name+`"}},"steps":[`+steps+`]}}`).ID
			s.want(200, "ann", "POST", "/flows/"+id+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", s.do("ann", "GET", "/flows/"+id, "").header.Get("ETag"))
			return id
		}
		create := func(step, card, points, more string) string {
			return `{"stepId":"` + step + `","operationId":"create_point_move","requestBody":{"card_id":"` + card + `","reason":"` + step + `","points":` + points + more + `}}`
		}
		ends := func(flow, status, row string) {
			t.Helper()
			for end := time.Now().Add(pgtest.Patience); ; time.Sleep(20 * time.Millisecond) {
				if runs := s.want(200, "ann", "GET", "/flow_runs?flow_id="+flow, "").Items; len(runs) == 1 && runs[0].Status == status {
					if steps := s.want(200, "ann", "GET", "/flow_steps?flow_run_id="+runs[0].ID, ""); row != "" && !strings.Contains(steps.text, `"row":"`+row+`"`) {
						t.Errorf("the steps: %s, want a refusal by %s", steps.text, row)
					}
					return
				} else if time.Now().After(end) {
					t.Fatalf("the runs: %+v, want one that is %s", runs, status)
				}
			}
		}
		start := func(name string) (card string) { // by a new card of that name
			t.Helper()
			return s.want(201, "ann", "POST", "/cards", `{"name":"start `+name+`","person":"bob"}`).ID
		}
		welcome := flow("welcome", create("welcome", "$input.id", "10", ""))
		card := start("welcome")
		ends(welcome, "completed", "")
		s.has(card, "10")

		card = s.card("lan")
		given := s.given(card, "7")
		for name, c := range map[string]struct{ step, row string }{
			"deletes": {`{"stepId":"deletes","operationId":"delete_point_move","parameters":{"id":"` + given + `"}}`, "moves-stay"},
			"spends":  {create("spends", card, "-1", ""), "spend-your-own"},
			"takes":   {create("takes", card, "-7", `,"takes_back_id":"`+given+`"`), "shop-takes-back"},
		} {
			id := flow(name, c.step)
			start(name)
			ends(id, "incident", c.row)
		}
		s.has(card, "7")
	}, anything)
}

// TestNoRuleOfTheShopOpensNothing: the rules as they stand are saved with no warning of a row that opens nothing.
func TestNoRuleOfTheShopOpensNothing(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		var idle int
		if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM decision_versions WHERE warnings::text LIKE '%row_idle%'`).Scan(&idle); err != nil || idle != 0 {
			t.Errorf("%d tables have such a row: %v", idle, err)
		}
	})
}

// apart is the cards that stored/check.sql names.
func apart(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), string(file("stored/check.sql")))
	if err != nil {
		t.Fatal(err)
	}
	cards, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (id string, err error) { return id, r.Scan(&id, nil, nil) })
	if err != nil {
		t.Fatal(err)
	}
	return cards
}

// TestTheStoredSum: nobody writes it, it is that of the moves, and check.sql finds the card where it is not.
func TestTheStoredSum(t *testing.T) {
	t.Parallel()
	s := open(t, "stored", anything)
	card, other := s.card("lan"), s.card("lan")
	s.given(card, "30")
	s.given(other, "5")
	a := s.want(200, "lan", "GET", "/cards/"+card, "")
	if a.Balance != 30.0 {
		t.Errorf("the card: %s", a.text)
	}
	s.want(400, "ann", "PATCH", "/cards/"+card, `{"balance":1000}`, "If-Match", a.header.Get("ETag"), "Content-Type", "application/merge-patch+json")
	s.want(400, "lan", "POST", "/cards", `{"name":"rich","balance":1000}`)
	if cards := apart(t, s.pool); len(cards) != 0 {
		t.Errorf("check.sql finds %q", cards)
	}
	if _, err := s.pool.Exec(t.Context(), `UPDATE cards SET balance = 31 WHERE id = $1`, card); err != nil {
		t.Fatal(err)
	}
	if cards := apart(t, s.pool); len(cards) != 1 || cards[0] != card {
		t.Errorf("check.sql finds %q, want the card %s", cards, card)
	}
}

// TestTheSumsAreMadeWhileMovesAre: balance.sql on a database that has moves, while 16 writers make more, leaves no card apart from its moves, though
// each of its two statements is sent alone: what must be done at once is one statement.
func TestTheSumsAreMadeWhileMovesAre(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // a trigger is made
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, ddl(t, "stored")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(t.Context(), `INSERT INTO cards (id, name, person, version, created_at, updated_at) SELECT gen_random_uuid(), 'a card', 'lan', 1, now(), now() FROM generate_series(1, 50000);
		INSERT INTO point_moves (id, card_id, reason, points, version, created_at, updated_at) SELECT gen_random_uuid(), id, 'before', 10, 1, now(), now() FROM cards, generate_series(1, 3)`); err != nil {
		t.Fatal(err)
	}
	var busy []string // the cards the writers use, the last the UPDATE comes to
	if err := pool.QueryRow(t.Context(), `SELECT array_agg(id::text) FROM (SELECT id FROM cards ORDER BY ctid DESC LIMIT 8) c`).Scan(&busy); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var made atomic.Int64
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for ctx.Err() == nil {
				if _, err := pool.Exec(t.Context(), `INSERT INTO point_moves (id, card_id, reason, points, version, created_at, updated_at) VALUES (gen_random_uuid(), $1, 'meanwhile', 1, 1, now(), now())`, busy[i%8]); err != nil {
					t.Error(err)
					return
				}
				made.Add(1)
			}
		})
	}
	until := func(n int64) {
		t.Helper()
		for end := time.Now().Add(pgtest.Patience); made.Load() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) || t.Failed() {
				t.Fatalf("%d moves were made, want %d", made.Load(), n)
			}
		}
	}
	until(100)
	c, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first, second, _ := strings.Cut(string(file("stored/balance.sql")), "\nDO ")
	for _, statement := range []string{first, "DO " + second} { // each on its own: the extended protocol takes no two
		if _, err := c.Conn().PgConn().ExecParams(t.Context(), statement, nil, nil, nil, nil).Close(); err != nil {
			t.Fatal(err)
		}
	}
	c.Release()
	until(made.Load() + 100)
	stop()
	wg.Wait()
	if cards := apart(t, pool); len(cards) != 0 {
		t.Errorf("%d cards are apart from their moves", len(cards))
	}
}

// TestTheRulesHoldForMoney: a decimal is counted to the last cent, by the sum of the moves and by a stored sum of its places, and one with more places is
// refused and not rounded.
func TestTheRulesHoldForMoney(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"money", "kept"} {
		t.Run(f, func(t *testing.T) { t.Parallel(); countsCents(t, open(t, f)) })
	}
}

func countsCents(t *testing.T, s shop) {
	card := s.card("lan")
	s.given(card, `"1.00"`)
	for range 2 {
		s.want(201, "lan", "POST", "/point_moves", moving(card, `"-0.40"`))
	}
	if a := s.move("lan", card, `"-0.40"`); !a.refusedBy("not-enough-points") {
		t.Errorf("0.40 of 0.20: %d %s", a.code, a.text)
	}
	s.has(card, "0.20")
	s.want(201, "lan", "POST", "/point_moves", moving(card, `"-0.20"`))
	s.given(card, `"0.10"`)
	s.given(card, `"0.20"`)
	s.want(400, "lan", "POST", "/point_moves", moving(card, `"-0.295"`))
	if a := s.move("lan", card, `"-0.31"`); !a.refusedBy("not-enough-points") {
		t.Errorf("a cent more than there is: %d %s", a.code, a.text)
	}
	if a := s.move("lan", card, `"-0.30"`); a.code != 201 {
		t.Errorf("all there is: %d %s", a.code, a.text)
	}
	s.has(card, "0.00")
	if s.want(200, "lan", "GET", "/cards/"+card, "").Balance != nil && len(apart(t, s.pool)) != 0 {
		t.Error("the stored sum is not that of the moves")
	}
}

// TestTheRequestOfThePage: the request docs/balances.md shows, by a card that has too little, is answered as it shows; and counts once when it is sent twice.
func TestTheRequestOfThePage(t *testing.T) {
	t.Parallel()
	block := func(lang string) string {
		t.Helper()
		m := regexp.MustCompile("(?s)```"+lang+"\n([^`]*?)\n```").FindAllStringSubmatch(string(file("../../docs/balances.md")), -1)
		if len(m) == 0 {
			t.Fatalf("docs/balances.md has no block of %s", lang)
		}
		return m[len(m)-1][1]
	}
	s := open(t, "summed")
	card := s.card("lan")
	s.given(card, "30")
	request := func(who string) string {
		t.Helper()
		sh := exec.CommandContext(t.Context(), "sh", "-c", strings.Replace(block("sh"), "localhost:8080", strings.TrimPrefix(s.url, "http://"), 1))
		sh.Env = append(os.Environ(), "TOKEN="+who, "CARD="+card)
		out, err := sh.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	for _, who := range []string{"ann", "lan"} {
		if got, want := request(who), block("text"); got != want {
			t.Errorf("the answer is\n%s\nand the page shows\n%s", got, want)
		}
	}
	s.given(card, "30")
	if first := request("ann"); !strings.Contains(first, `"id"`) || first != request("ann") {
		t.Errorf("the request sent twice: %s", first)
	}
	s.has(card, "20")
}

// BenchmarkASpend is the measure of docs/balances.md: a spend over HTTP in a shop of 2,000 cards, whose moves lie in the order in which people come, that is
// none. 20 of the cards have the moves the name says, the others 100. One till spends, and then 20 at once, each from a card of its own.
//
//	go test -run '^$' -bench ASpend -benchtime 200x ./examples/points
func BenchmarkASpend(b *testing.B) {
	for _, moves := range []int{100, 1_000, 10_000} {
		for _, f := range []string{"summed", "stored"} {
			s := open(b, f)
			for _, sql := range []string{
				`ALTER TABLE point_moves DISABLE TRIGGER USER`,
				`INSERT INTO cards (id, name, person, version, created_at, updated_at) SELECT gen_random_uuid(), 'a card', CASE WHEN n <= 20 THEN 'lan' ELSE 'bob' END, 1, now(), now() FROM generate_series(1, 2000) n`,
				fmt.Sprintf(`INSERT INTO point_moves (id, card_id, reason, points, version, created_at, updated_at) SELECT gen_random_uuid(), c.id, 'a test', 1000, 1, now(), now()
					FROM cards c, generate_series(1, %d) n WHERE n <= 100 OR c.person = 'lan' ORDER BY random()`, moves),
				`ALTER TABLE point_moves ENABLE TRIGGER USER`,
			} {
				if _, err := s.pool.Exec(b.Context(), sql); err != nil {
					b.Fatal(err)
				}
			}
			measure(b, s, f, moves)
		}
	}
	for _, f := range []string{"summed", "stored"} { // one card of a million
		s := open(b, f)
		card := s.card("lan")
		if _, err := s.pool.Exec(b.Context(), `ALTER TABLE point_moves DISABLE TRIGGER USER;
			INSERT INTO point_moves (id, card_id, reason, points, version, created_at, updated_at) SELECT gen_random_uuid(), '`+card+`', 'a test', 1000, 1, now(), now() FROM generate_series(1, 1000000);
			ALTER TABLE point_moves ENABLE TRIGGER USER`); err != nil {
			b.Fatal(err)
		}
		measure(b, s, f, 1_000_000)
	}
}

func measure(b *testing.B, s shop, f string, moves int) {
	for _, sql := range []string{`VACUUM ANALYZE point_moves`, `VACUUM ANALYZE cards`} {
		if _, err := s.pool.Exec(b.Context(), sql); err != nil {
			b.Fatal(err)
		}
	}
	if f == "stored" {
		if _, err := s.pool.Exec(b.Context(), `UPDATE cards c SET balance = (SELECT coalesce(sum(points), 0) FROM point_moves WHERE card_id = c.id)`); err != nil {
			b.Fatal(err)
		}
	}
	rows, err := s.pool.Query(b.Context(), `SELECT id::text FROM cards WHERE person = 'lan'`)
	if err != nil {
		b.Fatal(err)
	}
	cards, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		b.Fatal(err)
	}
	for _, tills := range []int{1, 20} {
		if tills > len(cards) {
			continue
		}
		b.Run(fmt.Sprintf("%d/%s/%dtills", moves, f, tills), func(b *testing.B) {
			var next, slowest, again atomic.Int64
			var wg sync.WaitGroup
			for i := range tills {
				wg.Go(func() {
					for next.Add(1) <= int64(b.N) {
						start := time.Now()
						for {
							a := s.move("ann", cards[i], "-1")
							if a.code == 201 {
								break
							}
							if a.Code != "contention" && a.Code != "timeout" {
								b.Errorf("%d %s", a.code, a.text)
								return
							}
							again.Add(1)
						}
						if took := int64(time.Since(start)); took > slowest.Load() { // (two at once may lose one: it is a hint)
							slowest.Store(took)
						}
					}
				})
			}
			wg.Wait()
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "spends/s")
			b.ReportMetric(float64(slowest.Load())/1e6, "slowest-ms")
			b.ReportMetric(float64(again.Load()), "sent-again")
		})
	}
}
