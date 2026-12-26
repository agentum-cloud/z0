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
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/points/schema"
	"github.com/agentum-cloud/z0/examples/points/stored"
	"github.com/agentum-cloud/z0/pgtest"
)

// form is a way to keep a balance: the resources, the SQL beside their tables, and the input `balance` that takes the place of the seed's.
type form struct {
	schemas []z0.Interface
	sql     string
	balance string
}

var forms = map[string]form{
	"summed": {schemas: []z0.Interface{schema.Card{}, schema.PointMove{}}},
	"stored": {[]z0.Interface{stored.Card{}, stored.PointMove{}}, "stored/balance.sql", "stored/balance.json"},
	"money":  {schemas: []z0.Interface{schema.Card{}, PointMove{}}},
}

// PointMove is a move of money: the rules are the same.
type PointMove struct{ schema.PointMove }

func (PointMove) Fields() []z0.Field {
	return []z0.Field{z0.String("reason").MaxLen(200), z0.Decimal("points", 12, 2).Check(`{"field": "points", "ne": 0}`)}
}

func (PointMove) Edges() []z0.Edge {
	return []z0.Edge{z0.To("card", schema.Card{}), z0.To("takes_back", PointMove{}).Optional().Unique()}
}

// TestMain is the app itself when POINTS_FORM names a form: `ddl` prints its tables.
func TestMain(m *testing.M) {
	_ = os.Setenv("Z0_OWNER", "ann") // the deploy: the shop is Ann's
	if f, ok := forms[os.Getenv("POINTS_FORM")]; ok {
		z0.Run(f.schemas, z0.WithSeed(f.seed())) // exits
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

// seed is policy/seed.json with the input `balance` of the form, and the rows more after those of each table.
func (f form) seed(more ...string) []byte {
	var tables []map[string]any
	if err := json.Unmarshal(file("policy/seed.json"), &tables); err != nil {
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

// verify signs in Ann, whose shop it is, Lan and Bob, who have a card, and the AI of Ann and of Lan.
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

func open(t testing.TB, f string, rows ...string) shop {
	t.Helper()
	ddl := exec.Command(os.Args[0], "ddl")
	ddl.Env = append(os.Environ(), "POINTS_FORM="+f)
	out, err := ddl.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	statements := []string{string(out)}
	if forms[f].sql != "" {
		statements = append(statements, string(file(forms[f].sql)))
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, statements...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app, err := z0.New(forms[f].schemas, z0.WithSeed(forms[f].seed(rows...)), z0.WithPool(pool), z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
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
	Balance *int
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

func (s shop) card(who string) string {
	s.Helper()
	return s.want(201, who, "POST", "/cards", `{"name":"the card of `+who+`"}`).ID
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
	if a := s.want(200, "ann", "GET", "/cards/"+card, ""); a.Balance != nil && fmt.Sprint(*a.Balance) != sum || strings.HasPrefix(sum, "-") {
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

// TestOfTwentySpendsAtOnceFivePass: a card that has enough for five pays five times and not once more, and each of the others is told why.
func TestOfTwentySpendsAtOnceFivePass(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card := s.card("lan")
		s.given(card, "50")
		var got [20]answer
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() { got[i] = s.settled("lan", card, "-10", fmt.Sprint("sale-", i)) })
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
// allows them anything.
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
			if a := s.move(who, card, "-500", takingBack(wrong)); a.code != 403 {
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

// TestNobodySpendsThePointsOfAnother: nor gives points to themselves, nor learns from the answer how many the other has. The shop spends nobody's.
func TestNobodySpendsThePointsOfAnother(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, s shop) {
		card, none := s.card("lan"), "00000000-0000-4000-8000-000000000000"
		given := s.given(card, "100")
		for _, who := range []string{"bob", "bob-ai", "ann", "ann-ai"} {
			little, much, absent := s.move(who, card, "-1"), s.move(who, card, "-101"), s.move(who, none, "-1")
			if !little.refusedBy("spend-your-own") || little.text != much.text || little.text != absent.text {
				t.Errorf("%s spends the points of lan: %d %s, %s, and of no card %s", who, little.code, little.text, much.text, absent.text)
			}
		}
		for _, back := range []string{none, given} { // by no move and by one of another card he asks the same
			card := s.card("lan")
			s.given(card, "100")
			if little, much := s.move("bob", card, "-1", takingBack(back)), s.move("bob", card, "-101", takingBack(back)); little.code != 403 || little.text != much.text {
				t.Errorf("bob takes back what is no move of the card: %d %s, %s", little.code, little.text, much.text)
			}
		}
		for who, points := range map[string]string{"lan": "5", "lan-ai": "5", "bob": "5"} {
			if a := s.move(who, card, points); a.code != 403 {
				t.Errorf("%s gives points: %d %s", who, a.code, a.text)
			}
		}
		s.want(404, "bob", "GET", "/cards/"+card, "")
		s.want(404, "bob", "GET", "/point_moves/"+given, "")
		if a := s.want(200, "bob", "GET", "/point_moves", ""); len(a.Items) != 0 {
			t.Errorf("bob lists %s", a.text)
		}
		if a := s.want(200, "lan", "GET", "/point_moves?card_id="+card, ""); len(a.Items) != 1 {
			t.Errorf("lan lists %s", a.text)
		}
		s.has(card, "100")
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

// TestAWorkflowObeysTheRules: a workflow gives points once a row admits it, and though a row allows it anything it spends no more than there is, spends
// no card that is not its own, and deletes no move.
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
			return s.want(201, "bob", "POST", "/cards", `{"name":"start `+name+`"}`).ID
		}
		welcome := flow("welcome", create("welcome", "$input.id", "10", ""))
		card := start("welcome")
		ends(welcome, "completed", "")
		s.has(card, "10")

		card = s.card("lan")
		spent, kept := s.given(card, "7"), s.given(card, "4")
		if a := s.move("lan", card, "-6"); a.code != 201 {
			t.Fatalf("lan spends: %d %s", a.code, a.text)
		}
		for name, c := range map[string]struct{ step, row string }{
			"deletes": {`{"stepId":"deletes","operationId":"delete_point_move","parameters":{"id":"` + kept + `"}}`, "moves-stay"},
			"spends":  {create("spends", card, "-1", ""), "spend-your-own"},
			"halves":  {create("halves", card, "-3", `,"takes_back_id":"`+kept+`"`), "take-back-whole"},
			"takes":   {create("takes", card, "-7", `,"takes_back_id":"`+spent+`"`), "not-enough-points"},
		} {
			id := flow(name, c.step)
			start(name)
			ends(id, "incident", c.row)
		}
		s.has(card, "5")
	}, anything)
}

// TestTheStoredSum: nobody writes it, it is that of the moves, and check.sql finds the card where it is not.
func TestTheStoredSum(t *testing.T) {
	t.Parallel()
	s := open(t, "stored", anything)
	card, other := s.card("lan"), s.card("lan")
	s.given(card, "30")
	s.given(other, "5")
	apart := func() (cards []string) {
		t.Helper()
		rows, err := s.pool.Query(t.Context(), string(file("stored/check.sql")))
		if err != nil {
			t.Fatal(err)
		}
		cards, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (id string, err error) { return id, r.Scan(&id, nil, nil) })
		if err != nil {
			t.Fatal(err)
		}
		return cards
	}
	a := s.want(200, "lan", "GET", "/cards/"+card, "")
	if a.Balance == nil || *a.Balance != 30 {
		t.Errorf("the card: %s", a.text)
	}
	s.want(400, "ann", "PATCH", "/cards/"+card, `{"balance":1000}`, "If-Match", a.header.Get("ETag"), "Content-Type", "application/merge-patch+json")
	s.want(400, "lan", "POST", "/cards", `{"name":"rich","balance":1000}`)
	if cards := apart(); len(cards) != 0 {
		t.Errorf("check.sql finds %q", cards)
	}
	if _, err := s.pool.Exec(t.Context(), `UPDATE cards SET balance = 31 WHERE id = $1`, card); err != nil {
		t.Fatal(err)
	}
	if cards := apart(); len(cards) != 1 || cards[0] != card {
		t.Errorf("check.sql finds %q, want the card %s", cards, card)
	}
}

// TestTheRulesHoldForMoney: a decimal is counted to the last cent, and one with more places is refused and not rounded.
func TestTheRulesHoldForMoney(t *testing.T) {
	t.Parallel()
	s := open(t, "money")
	card := s.card("lan")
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
	request := func() string {
		t.Helper()
		sh := exec.CommandContext(t.Context(), "sh", "-c", strings.Replace(block("sh"), "localhost:8080", strings.TrimPrefix(s.url, "http://"), 1))
		sh.Env = append(os.Environ(), "LAN=lan", "CARD="+card)
		out, err := sh.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if got, want := request(), block("text"); got != want {
		t.Errorf("the answer is\n%s\nand the page shows\n%s", got, want)
	}
	s.given(card, "30")
	if first := request(); !strings.Contains(first, `"id"`) || first != request() {
		t.Errorf("the request sent twice: %s", first)
	}
	s.has(card, "20")
}

// BenchmarkASpend is the measure of docs/balances.md: one spend over HTTP, by the moves the card has and the form of the balance.
//
//	go test -run '^$' -bench ASpend -benchtime 50x ./examples/points
func BenchmarkASpend(b *testing.B) {
	for _, f := range []string{"summed", "stored"} {
		s := open(b, f)
		for _, moves := range []int{100, 10_000, 100_000, 1_000_000} {
			card := s.card("lan")
			for _, sql := range []string{
				`ALTER TABLE point_moves DISABLE TRIGGER USER`,
				fmt.Sprintf(`INSERT INTO point_moves (id, card_id, reason, points, version, created_at, updated_at) SELECT gen_random_uuid(), '%s', 'a test', 1000, 1, now(), now() FROM generate_series(1, %d)`, card, moves),
				`ALTER TABLE point_moves ENABLE TRIGGER USER`, `VACUUM ANALYZE point_moves`,
			} {
				if _, err := s.pool.Exec(b.Context(), sql); err != nil {
					b.Fatal(err)
				}
			}
			if f == "stored" {
				if _, err := s.pool.Exec(b.Context(), `UPDATE cards SET balance = $2 WHERE id = $1`, card, moves*1000); err != nil {
					b.Fatal(err)
				}
			}
			b.Run(fmt.Sprintf("%s/%d", f, moves), func(b *testing.B) {
				for b.Loop() {
					if a := s.move("lan", card, "-1"); a.code != 201 {
						b.Fatalf("%d %s", a.code, a.text)
					}
				}
			})
		}
	}
}
