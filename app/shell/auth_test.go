package shell

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/moncore/apitoken"
)

func (f *fixture) as(id string) func(*http.Request) {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: "notes_session", Value: id})
		r.Header.Set("X-CSRF-Token", f.Sessions.CSRFToken(id))
	}
}

func TestLoginPost_RateLimitedAfterRepeatedFailures(t *testing.T) {
	f := newFixture(t, nil)
	f.setPassword(t, "secret")
	for range 3 {
		f.loginRL.Fail("127.0.0.1")
	}
	w := serve(f.handler(), "POST", "/login", f.anonForm(url.Values{"password": {"secret"}}), nil)
	if !strings.Contains(w.Body.String(), "Wait 4 seconds before trying again.") || len(w.Result().Cookies()) != 0 {
		t.Errorf("a login after three failures = %d, cookies %v\n%s", w.Code, w.Result().Cookies(), w.Body.String())
	}
}

func TestLogoutEndsTheSession(t *testing.T) {
	f := newFixture(t, nil)
	f.setPassword(t, "secret")
	id := f.Sessions.Create(1)
	w := serve(f.handler(), "POST", "/logout", url.Values{}, f.as(id))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("logout = %d %q", w.Code, w.Header().Get("Location"))
	}
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Name != "notes_session" || c[0].MaxAge >= 0 {
		t.Errorf("logout cookies = %+v, want the session cookie expired", c)
	}
	if f.Sessions.Valid(id) {
		t.Error("the session outlived its logout")
	}
}

func TestRemovingThePasswordNeedsTheCurrentOneAndEndsEverySession(t *testing.T) {
	f := newFixture(t, nil)
	f.setPassword(t, "secret")
	id, other := f.Sessions.Create(1), f.Sessions.Create(1)
	remove := func(current string) string {
		return serve(f.handler(), "POST", "/settings/auth/remove-password", url.Values{"current_password": {current}}, f.as(id)).Body.String()
	}
	if body := remove("wrong"); !strings.Contains(body, "Current password is incorrect.") || !f.authEnabled() {
		t.Fatalf("a wrong current password = %q", body)
	}
	if body := remove("secret"); !strings.Contains(body, "Password removed. Authentication is now disabled.") {
		t.Fatalf("removal = %q", body)
	}
	file, err := f.o.Settings.Read(f.path, "")
	if err != nil || file.Auth.EnablePassword || file.Auth.PasswordHash != "" {
		t.Errorf("the file holds %+v %v", file.Auth, err)
	}
	if f.Sessions.Valid(id) || f.Sessions.Valid(other) {
		t.Error("a session outlived the password's removal")
	}
}

func TestTokenPrivilegesAreShownSavedAndRefused(t *testing.T) {
	f := newFixture(t, func(o *Options[testConfig]) {
		o.Tokens.ManagedBy = func(id string) string {
			if id == "held" {
				return "the notes feed"
			}
			return ""
		}
	})
	tokens := apitoken.List{{ID: "own", Name: "own", Scopes: []string{"read", "write"}}, {ID: "held", Name: "feed", Scopes: []string{"read"}}}
	if err := f.WithConfig(func(c *testConfig) error { c.Auth.Tokens = tokens; return nil }); err != nil {
		t.Fatal(err)
	}
	h := f.handler()
	if w := serve(h, "GET", "/settings/auth/tokens/own/privileges", nil, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="write"`) {
		t.Errorf("the dialog = %d\n%s", w.Code, w.Body.String())
	}
	if w := serve(h, "GET", "/settings/auth/tokens/gone/privileges", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("the dialog of an unknown token = %d", w.Code)
	}
	w := serve(h, "POST", "/settings/auth/tokens/own/privileges", f.anonForm(url.Values{"scope": {"read", "delete"}}), htmx)
	if got := f.Conf.Current().Auth.Tokens.ByID("own").Scopes; !slices.Equal(got, []string{"read"}) || !strings.Contains(w.Body.String(), "Token privileges saved.") {
		t.Errorf("saved scopes %v\n%s", got, w.Body.String())
	}
	for id, want := range map[string]string{"held": "managed by the notes feed", "gone": "Token not found."} {
		if body := serve(h, "POST", "/settings/auth/tokens/"+id+"/privileges", f.anonForm(url.Values{"scope": {"write"}}), htmx).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s: %q, want %q", id, body, want)
		}
	}
	if got := f.Conf.Current().Auth.Tokens.ByID("held").Scopes; !slices.Equal(got, []string{"read"}) {
		t.Errorf("a managed token's scopes changed to %v", got)
	}
}
