package shell

import (
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
	"golang.org/x/crypto/bcrypt"
)

type testConfig struct {
	SetupDone bool           `toml:"setup_done"`
	Server    config.Server  `toml:"server"`
	Auth      config.Auth    `toml:"auth"`
	Log       config.Log     `toml:"log"`
	Desktop   config.Desktop `toml:"desktop"`
	Notes     string         `toml:"notes"`

	loaded config.Loaded
}

func (c *testConfig) shared() config.Shared {
	return config.Shared{SetupDone: &c.SetupDone, Server: &c.Server, Auth: &c.Auth, Log: &c.Log, Desktop: &c.Desktop, Loaded: &c.loaded}
}

func testLoader() *config.Loader[testConfig] {
	return &config.Loader[testConfig]{
		App: "notes",
		Defaults: func(bool) *testConfig {
			return &testConfig{Server: config.Server{BindAddress: "127.0.0.1:9000", BaseURL: "http://example.com"}, Auth: config.DefaultAuth(), Log: config.DefaultLog(), Desktop: config.DefaultDesktop()}
		},
		Shared: (*testConfig).shared,
	}
}

const appTemplates = `{{define "theme_preview"}}preview {{.Name}} {{.App}}{{end}}{{define "shell/notfound"}}missing {{.}}{{end}}{{define "created"}}secret {{.Name}} {{.Token}}{{end}}`

var testStatic = fstest.MapFS{
	"appicon.png": {Data: []byte("icon")},
	"main.css":    {Data: []byte(":root{--bg:#000}")},
}

type fixture struct {
	*Server[testConfig]
	path string
}

func newFixture(t *testing.T, edit func(*Options[testConfig])) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notes.toml")
	l := testLoader()
	c, err := l.Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	conf := l.Provider(c)
	conf.Persist(path, "")
	tmpl, err := template.New("").Funcs(webui.Funcs("v1")).ParseFS(webui.Templates, "*.html")
	if err == nil {
		tmpl, err = tmpl.ParseFS(theme.Templates, "*.html")
	}
	if err == nil {
		tmpl, err = tmpl.Parse(appTemplates)
	}
	if err != nil {
		t.Fatal(err)
	}
	o := Options[testConfig]{
		App: "notes", Name: "notes", Title: "Notes",
		Settings: l, Conf: conf, ConfigPath: path,
		Templates: tmpl, Static: testStatic, Assets: "v1",
		Themes: Themes{
			Builtin: []theme.Theme{{Name: "dark", Builtin: true}},
			Art:     map[string]string{"dark": "/static/"},
			FS:      testStatic,
			Route:   "/settings/theme",
		},
		SetupRefusal: "notes is not set up",
		NotFound:     NotFound{Data: func(r *http.Request) any { return r.URL.Path }},
		Tokens:       Tokens[testConfig]{Scopes: []string{"read", "write"}, Created: "created"},
		FolderKinds:  []string{"config"},
		Folder:       func(string) (string, bool) { return filepath.Dir(path), true },
	}
	if edit != nil {
		edit(&o)
	}
	s := New(o)
	t.Cleanup(s.EndWaits)
	return &fixture{Server: s, path: path}
}

func (f *fixture) handler() http.Handler {
	rt := f.NewRoutes()
	f.Register(rt)
	rt.Free("GET /{$}", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("home")) })
	rt.Free("GET /", f.NotFoundHandler)
	rt.Unguarded("GET /api/v1/things", func(w http.ResponseWriter, r *http.Request) { httpx.WriteJSON(w, http.StatusOK, "things") })
	return f.Wrap(rt)
}

func (f *fixture) setPassword(t *testing.T, password string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.WithConfig(func(c *testConfig) error {
		c.Auth.EnablePassword, c.Auth.PasswordHash = true, string(hash)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func serve(h http.Handler, method, target string, form url.Values, edit func(*http.Request)) *httptest.ResponseRecorder {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	r.RemoteAddr = "127.0.0.1:5000"
	r.Host = "127.0.0.1:9000"
	if edit != nil {
		edit(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func htmx(r *http.Request) { r.Header.Set("HX-Request", "true") }

func (f *fixture) anonForm(v url.Values) url.Values {
	v.Set("_csrf", f.Sessions.CSRFToken(session.Anon))
	return v
}

func TestSweepSessionsStopsWithItsContext(t *testing.T) {
	f := newFixture(t, nil)
	f.EndWaits()
	done := make(chan struct{})
	go func() {
		f.sweep()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep outlived the shutdown")
	}
}

func TestLoginTakesTheRightPasswordOnly(t *testing.T) {
	f := newFixture(t, nil)
	f.setPassword(t, "secret")
	h := f.handler()

	w := serve(h, "GET", "/", nil, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("a page without a session = %d %q, want the login", w.Code, w.Header().Get("Location"))
	}
	w = serve(h, "POST", "/login", f.anonForm(url.Values{"password": {"wrong"}}), nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Invalid password") {
		t.Errorf("a wrong password = %d, want the login page saying so", w.Code)
	}
	f.loginRL.Succeed("127.0.0.1")
	w = serve(h, "POST", "/login", f.anonForm(url.Values{"password": {"secret"}, "next": {"/notes"}}), nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/notes" {
		t.Fatalf("the right password = %d %q, want a redirect to next", w.Code, w.Header().Get("Location"))
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "notes_session" || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].MaxAge != 7*86400 {
		t.Fatalf("session cookie = %+v, want notes_session, HttpOnly, Lax, seven days", cookies)
	}
	w = serve(h, "GET", "/", nil, func(r *http.Request) { r.AddCookie(cookies[0]) })
	if w.Code != http.StatusOK || w.Body.String() != "home" {
		t.Errorf("a page with the session = %d %q", w.Code, w.Body.String())
	}
}

func TestLoginWaitsAfterAFailure(t *testing.T) {
	f := newFixture(t, nil)
	f.setPassword(t, "secret")
	h := f.handler()
	serve(h, "POST", "/login", f.anonForm(url.Values{"password": {"wrong"}}), nil)
	w := serve(h, "POST", "/login", f.anonForm(url.Values{"password": {"secret"}}), nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Wait 1 second before trying again.") || len(w.Result().Cookies()) != 0 {
		t.Errorf("a retry inside the wait = %d, want the login page asking to wait:\n%s", w.Code, w.Body.String())
	}
}

func TestLoginSaysWhenThePasswordIsOff(t *testing.T) {
	h := newFixture(t, nil).handler()
	w := serve(h, "GET", "/login", nil, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Password authentication is disabled.") {
		t.Errorf("/login with the password off = %d:\n%s", w.Code, w.Body.String())
	}
}

func TestAPasswordSetByTheEnvironmentStaysPut(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("pinned"), bcrypt.MinCost)
	t.Setenv("NOTES_AUTH_ENABLE_PASSWORD", "true")
	t.Setenv("NOTES_AUTH_PASSWORD_HASH", string(hash))
	f := newFixture(t, nil)
	h := f.handler()
	login := serve(h, "POST", "/login", f.anonForm(url.Values{"password": {"pinned"}}), nil)
	cookie := login.Result().Cookies()[0]
	form := url.Values{"current_password": {"pinned"}, "new_password": {"other"}, "_csrf": {f.Sessions.CSRFToken(cookie.Value)}}
	w := serve(h, "POST", "/settings/auth/password", form, func(r *http.Request) { r.AddCookie(cookie); htmx(r) })
	if !strings.Contains(w.Body.String(), "The password is set by NOTES_AUTH_") || bcrypt.CompareHashAndPassword([]byte(f.PasswordHash()), []byte("pinned")) != nil {
		t.Errorf("a pinned password changed from the page: %q", w.Body.String())
	}
}

func TestAFirstPasswordReloadsOntoItsSession(t *testing.T) {
	f := newFixture(t, nil)
	h := f.handler()
	w := serve(h, "POST", "/settings/auth/password", f.anonForm(url.Values{"new_password": {"fresh"}}), htmx)
	if w.Header().Get("HX-Refresh") != "true" || len(w.Result().Cookies()) != 1 || !f.authEnabled() {
		t.Errorf("a first password = refresh %q, cookies %v, on %v", w.Header().Get("HX-Refresh"), w.Result().Cookies(), f.authEnabled())
	}
}

func TestSetupRefusalCarriesTheAppsCORSAndLetsAPreflightThrough(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) {
		o.Profile.Active = true
		o.CORS = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		}
	})
	if err := f.WithConfig(func(c *testConfig) error { c.SetupDone = false; return nil }); err != nil {
		t.Fatal(err)
	}
	h := f.handler()
	w := serve(h, "GET", "/api/v1/things", nil, func(r *http.Request) { r.Header.Set("Origin", "moz-extension://x") })
	var body struct{ Code, Error string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != http.StatusConflict || body.Code != "setup_required" || body.Error != "notes is not set up" || w.Header().Get("Access-Control-Allow-Origin") != "moz-extension://x" {
		t.Errorf("refusal = %d %+v, origin %q", w.Code, body, w.Header().Get("Access-Control-Allow-Origin"))
	}
	w = serve(h, "OPTIONS", "/api/v1/things", nil, nil)
	if w.Code == http.StatusConflict {
		t.Error("a preflight was refused")
	}
	if w = serve(h, "GET", "/", nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup" {
		t.Errorf("a page before the first run = %d %q, want /setup", w.Code, w.Header().Get("Location"))
	}
	for _, path := range []string{"/health", "/login", "/theme.css", "/static/main.css", "/internal/browse"} {
		if w := serve(h, "GET", path, nil, nil); w.Code == http.StatusSeeOther {
			t.Errorf("%s waits for the first run", path)
		}
	}
}

func TestDesktopRoutesAnswerTheSameComputerOnly(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) { o.Profile.Active = true })
	h := f.handler()
	if w := serve(h, "GET", "/internal/browse?into=x", nil, nil); w.Code != http.StatusOK {
		t.Errorf("browse from here = %d", w.Code)
	}
	w := serve(h, "GET", "/internal/browse?into=x", nil, func(r *http.Request) { r.RemoteAddr = "192.0.2.7:4000" })
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "404 page not found") {
		t.Errorf("browse from another computer = %d %q, want a plain 404", w.Code, w.Body.String())
	}
}

func TestBrowseGoesUpToAFolderThatExists(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) { o.Profile.Active = true })
	dir := t.TempDir()
	w := serve(f.handler(), "GET", "/internal/browse?into=x&path="+url.QueryEscape(filepath.Join(dir, "gone", "deeper")), nil, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), filepath.Base(dir)) {
		t.Errorf("browse of a missing folder = %d:\n%s", w.Code, w.Body.String())
	}
}

func TestTokensAreCreatedScopedAndRevoked(t *testing.T) {
	var owned, revoked []string
	f := newFixture(t, func(o *Options[testConfig]) {
		o.Tokens.Owned = func(w http.ResponseWriter, r *http.Request, id string) bool {
			owned = append(owned, id)
			return id == "held"
		}
		o.Tokens.OnRevoke = func(c *testConfig) { revoked = append(revoked, c.Notes) }
	})
	h := f.handler()
	w := serve(h, "POST", "/settings/auth/tokens", f.anonForm(url.Values{"name": {"ci"}}), htmx)
	tokens := f.Conf.Current().Auth.Tokens
	if len(tokens) != 1 || !strings.Contains(w.Body.String(), "Token ci created.") || !strings.Contains(w.Body.String(), "secret ci ") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create = %v:\n%s", tokens, w.Body.String())
	}
	id := tokens[0].ID
	w = serve(h, "POST", "/settings/auth/tokens/"+id+"/privileges", f.anonForm(url.Values{"scope": {"read", "admin"}}), htmx)
	if got := f.Conf.Current().Auth.Tokens[0].Scopes; !slices.Equal(got, []string{"read"}) || !strings.Contains(w.Body.String(), "Token privileges saved.") {
		t.Errorf("scopes = %v:\n%s", got, w.Body.String())
	}
	withToken := func(r *http.Request) {
		htmx(r)
		r.Header.Set("X-CSRF-Token", f.Sessions.CSRFToken(session.Anon))
	}
	if w = serve(h, "DELETE", "/settings/auth/tokens/held", nil, withToken); w.Body.Len() != 0 {
		t.Errorf("a token the app holds was answered by the frame: %q", w.Body.String())
	}
	w = serve(h, "DELETE", "/settings/auth/tokens/"+id, nil, withToken)
	if len(f.Conf.Current().Auth.Tokens) != 0 || !strings.Contains(w.Body.String(), "Token revoked.") || len(revoked) == 0 {
		t.Errorf("revoke left %v, ran the hook %d times:\n%s", f.Conf.Current().Auth.Tokens, len(revoked), w.Body.String())
	}
	if !slices.Contains(owned, id) {
		t.Error("the app was not asked about the token first")
	}
}

func TestAPairedTokensPrivilegesStay(t *testing.T) {
	f := newFixture(t, nil)
	tok, _ := apitoken.New("peer", []string{"read"})
	tok.Paired = "other"
	if err := f.WithConfig(func(c *testConfig) error { return c.Auth.Tokens.Add(tok) }); err != nil {
		t.Fatal(err)
	}
	w := serve(f.handler(), "POST", "/settings/auth/tokens/"+tok.ID+"/privileges", f.anonForm(url.Values{"scope": {"write"}}), htmx)
	if !strings.Contains(w.Body.String(), "managed by a pairing") || !slices.Equal(f.Conf.Current().Auth.Tokens[0].Scopes, []string{"read"}) {
		t.Errorf("a paired token's scopes changed: %q", w.Body.String())
	}
}

func TestAThemeIsChosenAndRemoved(t *testing.T) {
	f := newFixture(t, nil)
	if err := os.MkdirAll(f.ThemesDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.ThemesDir(), "dusk.css"), []byte(":root{--bg:#111}"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := f.handler()
	w := serve(h, "POST", "/settings/theme", f.anonForm(url.Values{"theme": {"dusk"}}), htmx)
	if w.Code != http.StatusNoContent || w.Header().Get("HX-Redirect") != "/settings#themes" || f.Themes.Active().Name != "dusk" {
		t.Fatalf("choose = %d %q, active %q", w.Code, w.Header().Get("HX-Redirect"), f.Themes.Active().Name)
	}
	if w = serve(h, "GET", "/theme.css", nil, nil); !strings.Contains(w.Body.String(), "--bg:#111") {
		t.Errorf("theme.css = %q", w.Body.String())
	}
	if w = serve(h, "GET", "/settings/themes/dusk/preview", nil, nil); w.Body.String() != "preview dusk notes" {
		t.Errorf("preview = %q", w.Body.String())
	}
	w = serve(h, "POST", "/settings/theme/remove", f.anonForm(url.Values{"theme": {"dusk"}}), htmx)
	if w.Header().Get("HX-Retarget") != "#action-flash" || !strings.Contains(w.Body.String(), "Could not remove dusk") {
		t.Errorf("removing the theme in use = %q", w.Body.String())
	}
	serve(h, "POST", "/settings/theme", f.anonForm(url.Values{"theme": {""}}), htmx)
	w = serve(h, "POST", "/settings/theme/remove", f.anonForm(url.Values{"theme": {"dusk"}}), htmx)
	if w.Code != http.StatusNoContent || !strings.Contains(w.Header().Get("HX-Trigger"), "Removed theme dusk.") {
		t.Errorf("remove = %d %q", w.Code, w.Header().Get("HX-Trigger"))
	}
}

func TestThemeCSSUnderTheBuiltInLook(t *testing.T) {
	if w := serve(newFixture(t, nil).handler(), "GET", "/theme.css", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("theme.css = %d, want 404", w.Code)
	}
	w := serve(newFixture(t, func(o *Options[testConfig]) { o.Themes.EmptyCSS = true }).handler(), "GET", "/theme.css", nil, nil)
	if w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Errorf("an empty theme.css = %d %q", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestNotFoundFollowsTheApp(t *testing.T) {
	var api int
	f := newFixture(t, func(o *Options[testConfig]) {
		o.NotFound.SlashRedirect = true
		o.NotFound.API = func(w http.ResponseWriter) { api++; w.WriteHeader(http.StatusNotFound) }
	})
	h := f.handler()
	if w := serve(h, "GET", "/nothing", nil, nil); w.Code != http.StatusNotFound || w.Body.String() != "missing /nothing" {
		t.Errorf("page = %d %q", w.Code, w.Body.String())
	}
	if w := serve(h, "GET", "/nothing/?q=1", nil, nil); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/nothing?q=1" {
		t.Errorf("slash = %d %q", w.Code, w.Header().Get("Location"))
	}
	if serve(h, "GET", "/api/v1/nothing", nil, nil); api != 1 {
		t.Error("an API path got the page")
	}
}

func TestFormLimitLeavesTheAPIAlone(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) { o.MaxFormBytes = 16 })
	f.setPassword(t, "secret")
	h := f.handler()
	w := serve(h, "POST", "/login", url.Values{"password": {strings.Repeat("a", 64)}}, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("an oversized login = %d, want the refusal of a body it could not read", w.Code)
	}
	if w := serve(h, "GET", "/api/v1/things", nil, nil); w.Code != http.StatusOK {
		t.Errorf("the API = %d", w.Code)
	}
}

func TestAForeignHostNamesTheVariable(t *testing.T) {
	w := serve(newFixture(t, nil).handler(), "GET", "/", nil, func(r *http.Request) { r.Host = "evil.test" })
	if w.Code != http.StatusMisdirectedRequest || !strings.Contains(w.Body.String(), "notes does not answer to this host name: set server.base_url to it (NOTES_SERVER_BASE_URL)") {
		t.Errorf("foreign host = %d %q", w.Code, w.Body.String())
	}
}

func TestReadRoutesRunUnderTheAppsLock(t *testing.T) {
	var held bool
	f := newFixture(t, func(o *Options[testConfig]) {
		o.ReadLock = func(h http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) { held = true; h(w, r) }
		}
	})
	rt := f.NewRoutes()
	rt.Read("GET /r", func(http.ResponseWriter, *http.Request) {})
	rt.Free("GET /f", func(http.ResponseWriter, *http.Request) {})
	serve(rt, "GET", "/f", nil, nil)
	if held {
		t.Error("a free route took the lock")
	}
	serve(rt, "GET", "/r", nil, nil)
	if !held {
		t.Error("a read route ran without the lock")
	}
}

func TestHealthAnswersTheAppsFieldsBesideTheFrames(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) {
		o.Frame.Version = "1.2.3"
		o.CORS = func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Vary", "Origin") }
	})
	w := serve(f.handler(), "GET", "/health", nil, nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"app":"notes","status":"ok","version":"1.2.3"}`+"\n" || w.Header().Get("Vary") != "Origin" {
		t.Errorf("health = %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	f = newFixture(t, func(o *Options[testConfig]) {
		o.Health = func(h monwire.Health) any {
			h.API = 2
			return struct {
				monwire.Health
				Notes int `json:"notes"`
			}{h, 3}
		}
	})
	if w := serve(f.handler(), "GET", "/health", nil, nil); w.Body.String() != `{"app":"notes","status":"ok","version":"","api":2,"notes":3}`+"\n" {
		t.Errorf("health = %q", w.Body.String())
	}
}

func TestAnAppWithNoBuiltInLooksTakesTheFramesTwo(t *testing.T) {
	art := fstest.MapFS{
		"static/main.css":        {Data: []byte(":root{color-scheme: dark}")},
		"static/light/theme.css": {Data: []byte(":root{color-scheme: light}")},
	}
	f := newFixture(t, func(o *Options[testConfig]) { o.Themes = Themes{FS: art, Route: "/settings/theme"} })
	var names []string
	for _, th := range f.Themes.List() {
		names = append(names, th.Name)
	}
	if !slices.Equal(names, []string{"dark", "light"}) || f.Themes.Own != "dark" {
		t.Errorf("themes %v, own scheme %q", names, f.Themes.Own)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.path), "themes", "light", "theme.css")); err != nil {
		t.Errorf("the light look was not seeded: %v", err)
	}
}

func TestAppIsTheOptionsProgramName(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) { o.Name = "My notes" })
	if f.App() != "notes" || f.AppName() != "My notes" {
		t.Errorf("App() = %q, AppName() = %q", f.App(), f.AppName())
	}
}

func TestAPasswordTooLongSaysHowLongItMayBe(t *testing.T) {
	f := newFixture(t, nil)
	h := f.handler()
	w := serve(h, "POST", "/settings/auth/password", f.anonForm(url.Values{"new_password": {strings.Repeat("a", 73)}}), htmx)
	if !strings.Contains(w.Body.String(), "72 characters at most") || f.authEnabled() {
		t.Errorf("73 bytes = %q", w.Body.String())
	}
	if serve(h, "POST", "/settings/auth/password", f.anonForm(url.Values{"new_password": {strings.Repeat("a", 72)}}), htmx); !f.authEnabled() {
		t.Error("72 bytes were refused")
	}
}

func TestALineBreakInAPathStaysInItsLogLine(t *testing.T) {
	var out strings.Builder
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	h := loggingMiddleware(http.NotFoundHandler(), nil, func(p string) string { return strings.Replace(p, "/k/", "/<key>/", 1) })
	serve(h, "GET", "/a%0aINFO%20forged", nil, nil)
	serve(h, "GET", "/k/caf%C3%A9", nil, nil)
	if got := out.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, "/a%0AINFO") || !strings.Contains(got, "/<key>/café") {
		t.Errorf("log = %q", got)
	}
}
