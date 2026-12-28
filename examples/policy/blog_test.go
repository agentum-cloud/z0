package policy_test

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"

	"github.com/agentum-cloud/z0"
)

// Post is a blog post: a visitor reads the published ones, a signed-in author reads their own drafts too and writes only their own.
type Post struct{ z0.Schema }

func (Post) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(100),
		z0.Enum("status").Values("draft", "published").Default("draft").Optional(),
		z0.String("author").MaxLen(50),
	}
}

// postRules is the table of the posts, which the owner puts in force: a visitor (the app's key is z0.WithAnonymous()) may get and list the published ones, nothing else
// (a visitor's read is admitted only by a row marked "anonymous": true); a signed-in user reads the published posts and their
// own drafts, and writes only their own.
const postRules = `[{"name":"posts","resource":"post","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[
{"key":"visitor-published","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","in":["get","list"]},{"field":"status","eq":"published"}]},"then":{"effect":"allow"}},
{"key":"published","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["get","list"]},{"field":"status","eq":"published"}]},"then":{"effect":"allow"}},
{"key":"own","when":{"all":[{"field":"$actor.present","eq":true},{"field":"author","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}]}}]`

// A visitor (no Authorization header) reads the published posts and nothing else; a token is never a visitor.
func Example_visitor() {
	const api = "https://api.example.com"
	tokens := map[string]z0.Principal{
		"ann-s3cret": {Actor: "ann", Audience: []string{api}},
		"bob-s3cret": {Actor: "bob", Audience: []string{api}},
		owner:        {Actor: owner, Kind: z0.KindPerson, Audience: []string{api}},
	}
	verify := func(_ context.Context, token string) (z0.Principal, error) {
		for t, p := range tokens {
			if subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
				return p, nil
			}
		}
		return z0.Principal{}, z0.ErrInvalidToken
	}
	pg, drop, err := pgOption("testdata/blog_schema.sql")
	defer drop()
	if err != nil {
		fmt.Println(err)
		return
	}
	app, err := opened([]byte(postRules), []z0.Interface{Post{}}, pg, z0.WithAuth(api, verify, "https://idp.example.com"), z0.WithAnonymous())
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Close()
	do := func(token, method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	var draft struct{ ID string }
	_, b := do("ann-s3cret", "POST", "/posts", `{"title":"soon","author":"ann"}`)
	_ = json.Unmarshal([]byte(b), &draft)
	do("ann-s3cret", "POST", "/posts", `{"title":"hello","status":"published","author":"ann"}`)

	_, list := do("", "GET", "/posts", "")
	fmt.Println("a visitor lists:", strings.Count(list, `"title"`))
	code, _ := do("", "GET", "/posts/"+draft.ID, "")
	fmt.Println("a visitor gets a draft:", code)
	code, _ = do("", "POST", "/posts", `{"title":"spam","author":"x"}`)
	fmt.Println("a visitor writes:", code)
	code, _ = do("wrong", "GET", "/posts", "")
	fmt.Println("a bad token lists:", code)
	_, list = do("ann-s3cret", "GET", "/posts", "")
	fmt.Println("ann lists:", strings.Count(list, `"title"`))
	_, list = do("bob-s3cret", "GET", "/posts", "")
	fmt.Println("bob lists:", strings.Count(list, `"title"`))
	// Output:
	// a visitor lists: 1
	// a visitor gets a draft: 404
	// a visitor writes: 401
	// a bad token lists: 401
	// ann lists: 2
	// bob lists: 1
}
