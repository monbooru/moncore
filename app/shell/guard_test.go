package shell

import (
	"net/http"
	"testing"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/httpx"
)

func TestTheGuardLetsInATokenOfTheScopeOnly(t *testing.T) {
	tokens := apitoken.List{
		{ID: "r", TokenHash: apitoken.Hash("reader"), Scopes: []string{"read"}},
		{ID: "w", TokenHash: apitoken.Hash("writer"), Scopes: []string{"read", "write"}},
	}
	refuse := false
	g := Guard{
		Tokens: func() apitoken.List { return tokens },
		CORS: func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			if refuse {
				httpx.WriteError(w, http.StatusForbidden, "forbidden", "no")
			}
			return !refuse
		},
	}
	h := g.route("", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(apitoken.Of(r).ID)) })
	call := func(method, secret string) (int, string, string) {
		w := serve(h, method, "/api/v1/things", nil, func(r *http.Request) {
			if secret != "" {
				r.Header.Set("Authorization", "Bearer "+secret)
			}
		})
		return w.Code, w.Body.String(), w.Header().Get("Access-Control-Allow-Origin")
	}
	for _, c := range []struct {
		method, secret string
		code           int
		body           string
	}{
		{"GET", "reader", 200, "r"},
		{"POST", "reader", 403, `{"error":"token lacks the write scope","code":"insufficient_scope"}` + "\n"},
		{"POST", "writer", 200, "w"},
		{"GET", "", 401, `{"error":"missing or invalid authorization header","code":"unauthorized"}` + "\n"},
		{"GET", "stranger", 401, `{"error":"invalid bearer token","code":"unauthorized"}` + "\n"},
		{"GET", "reader", 200, "r"},
	} {
		if code, body, origin := call(c.method, c.secret); code != c.code || body != c.body || origin != "*" {
			t.Errorf("%s with %q = %d %q, origin %q", c.method, c.secret, code, body, origin)
		}
	}
	write := g.route("write", func(http.ResponseWriter, *http.Request) {})
	if w := serve(write, "GET", "/api/v1/things", nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer reader") }); w.Code != http.StatusForbidden {
		t.Errorf("a read token on a write route = %d", w.Code)
	}
	tokens = nil
	if code, _, _ := call("GET", "reader"); code != http.StatusServiceUnavailable {
		t.Errorf("with no token at all = %d, want 503", code)
	}
	refuse = true
	if code, body, _ := call("GET", "reader"); code != http.StatusForbidden || body == "r" {
		t.Errorf("a refused origin = %d %q", code, body)
	}
}

func TestAnAPIRouteTakesTheSettingsTokensAndTheAppsScope(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) {
		o.API = Guard{Scope: func(string) string { return "write" }}
	})
	tok, secret := apitoken.New("reader", []string{"read"})
	if err := f.WithConfig(func(c *testConfig) error { return c.Auth.Tokens.Add(tok) }); err != nil {
		t.Fatal(err)
	}
	rt := f.NewRoutes()
	rt.API("GET /api/v1/mine", "", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(apitoken.Of(r).Name)) })
	rt.API("GET /api/v1/read", "read", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(apitoken.Of(r).Name)) })
	rt.Unguarded("GET /api/v1/open", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("open")) })
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) }
	for _, c := range []struct {
		path string
		code int
		body string
	}{
		{"/api/v1/mine", 403, `{"error":"token lacks the write scope","code":"insufficient_scope"}` + "\n"},
		{"/api/v1/read", 200, "reader"},
		{"/api/v1/open", 200, "open"},
	} {
		if w := serve(rt, "GET", c.path, nil, bearer); w.Code != c.code || w.Body.String() != c.body {
			t.Errorf("%s = %d %q", c.path, w.Code, w.Body.String())
		}
	}
	if w := serve(rt, "GET", "/api/v1/read", nil, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("no token = %d", w.Code)
	}
}

func TestAMountedTableRunsInItsModeThroughItsWrap(t *testing.T) {
	var held, wrapped bool
	f := newFixture(t, func(o *Options[testConfig]) {
		o.ReadLock = func(h http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) { held = true; h(w, r) }
		}
	})
	sub := f.NewRoutes()
	sub.Unguarded("GET /api/v1/docs", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("docs")) })
	rt := f.NewRoutes()
	rt.Mount("GET /api/v1/", ModeRead, sub, func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { wrapped = true; h(w, r) }
	})
	if w := serve(rt, "GET", "/api/v1/docs", nil, nil); w.Body.String() != "docs" || !held || !wrapped {
		t.Errorf("mounted = %q, lock %v, wrap %v", w.Body.String(), held, wrapped)
	}
}

func TestAnAPIPatternGoesThroughTheGuardedMethodsOnly(t *testing.T) {
	f := newFixture(t, nil)
	h := func(http.ResponseWriter, *http.Request) {}
	panics := func(what string, register func(rt *Routes)) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s did not panic", what)
			}
		}()
		register(f.NewRoutes())
	}
	panics("Free under /api/", func(rt *Routes) { rt.Free("GET /api/v1/things", h) })
	panics("Read under /api/", func(rt *Routes) { rt.Read("POST /api/v1/things", h) })
	panics("Write under /api/", func(rt *Routes) { rt.Write("/api/", h) })
	panics("API outside /api/", func(rt *Routes) { rt.API("GET /things", "", h) })
	panics("Unguarded outside /api/", func(rt *Routes) { rt.Unguarded("GET /", h) })
	panics("Mount outside /api/", func(rt *Routes) { rt.Mount("GET /things/", ModeRead, f.NewRoutes(), nil) })
}

func TestAPageRouteThatReachesIntoTheAPIAnswersNotFoundThere(t *testing.T) {
	f := newFixture(t, nil)
	rt := f.NewRoutes()
	page := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("page")) }
	rt.Free("GET /{kind}/{name}", page)
	rt.Read("GET /", page)
	for path, want := range map[string]string{
		"/notes/one":    "page",
		"/elsewhere":    "page",
		"/api":          "page",
		"/api/v1/x":     "missing /api/v1/x",
		"/api/v1/x/y/z": "missing /api/v1/x/y/z",
	} {
		if w := serve(rt, "GET", path, nil, nil); w.Body.String() != want {
			t.Errorf("%s = %d %q, want %q", path, w.Code, w.Body.String(), want)
		}
	}
}
