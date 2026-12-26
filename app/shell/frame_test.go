package shell

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/monbooru/moncore/webui"
)

var frameApp = fstest.MapFS{"pages.html": {Data: []byte(`
{{define "home"}}{{template "shell/layout_head" .}}<main id="content">home</main>
{{template "shell/layout_end" .}}{{end}}
{{define "slot/nav"}}<a href="/notes" class="nav-notes">Notes</a>{{end}}
{{define "slot/keys"}}<li><kbd>g</kbd><kbd>n</kbd><span>Notes</span></li>{{end}}
{{define "notes_section"}}<section id="notes">notes of {{.Frame.App}}</section>{{end}}
{{define "slot/setup"}}<h2>Where are your notes?</h2>{{end}}
{{define "slot/footer_right"}}{{template "shell/version_link" .}} · {{end}}
`)}}

func frameFixture(t *testing.T, edit func(*Options[testConfig])) *fixture {
	t.Helper()
	tmpl, err := Parse(webui.Funcs("v1"), Layer{frameApp, []string{"*.html"}})
	if err != nil {
		t.Fatal(err)
	}
	return newFixture(t, func(o *Options[testConfig]) {
		o.Templates = tmpl
		o.Frame = Frame{Version: "1.2.3", RepoURL: "https://example.com/notes", DocURL: "https://example.com/notes/help", APIDocs: "/api/v1/docs"}
		if edit != nil {
			edit(o)
		}
	})
}

func (f *fixture) draw(t *testing.T, name string, data any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := f.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func wantInOrder(t *testing.T, body string, parts ...string) {
	t.Helper()
	at := 0
	for _, p := range parts {
		i := strings.Index(body[at:], p)
		if i < 0 {
			t.Fatalf("%q missing after byte %d of:\n%s", p, at, body)
		}
		at += i + len(p)
	}
}

func TestTheFrameDrawsAPageWithTheAppsSlots(t *testing.T) {
	f := frameFixture(t, nil)
	r := httptest.NewRequest("GET", "/", nil)
	body := f.draw(t, "home", f.Page(r, "", "Home"))
	wantInOrder(t, body, `data-app="notes"`, `/static/shared/base.css?v=v1`, `/static/shell/shell.css?v=v1`, `/static/main.css?v=v1`,
		`/static/shell/shell.js?v=v1`, `/static/main.js?v=v1`, `<a href="/notes" class="nav-notes">Notes</a><a href="/settings"`,
		`<main id="content">home</main>`, `<a href="https://example.com/notes" target="_blank" rel="noopener">notes</a> 1.2.3 · `,
		`shortcuts</a> &middot; </span><a href="https://example.com/notes/help" target="_blank" rel="noopener">help</a>`,
		`<a href="/api/v1/docs" target="_blank" rel="noopener">API</a>`, `<kbd>g</kbd><kbd>n</kbd>`, `<kbd>g</kbd><kbd>s</kbd>`)
	for _, absent := range []string{"sidebar-toggle", "main-layout", "manifest", "data-chord"} {
		if strings.Contains(body, absent) {
			t.Errorf("a page without a sidebar drew %q", absent)
		}
	}
}

func TestTheFooterLinksOnlyWhatTheAppGives(t *testing.T) {
	f := frameFixture(t, func(o *Options[testConfig]) { o.Frame = Frame{Version: "1.2.3"} })
	body := f.draw(t, "home", f.Page(httptest.NewRequest("GET", "/", nil), "", "Home"))
	wantInOrder(t, body, `</main>`, `notes 1.2.3 · `, `shortcuts</a></span>`)
	for _, absent := range []string{">help</a>", ">API</a>", ">notes</a>"} {
		if strings.Contains(body, absent) {
			t.Errorf("a frame with no links drew %q", absent)
		}
	}
}

func TestASidebarPageFollowsItsCookie(t *testing.T) {
	f := frameFixture(t, func(o *Options[testConfig]) {
		o.Frame.Sidebar = true
		o.Frame.LogoChord = "g g"
		o.Manifest = "/manifest.json"
	})
	r := httptest.NewRequest("GET", "/", nil)
	body := f.draw(t, "home", f.Page(r, "", "Home"))
	wantInOrder(t, body, `<link rel="manifest" href="/manifest.json">`, `<button id="sidebar-toggle"`, `id="logo" data-chord="g g"`,
		`<div id="main-layout">`, `<aside id="sidebar">`, `</main>`, `</div>`, `<footer id="footer">`)
	r.AddCookie(&http.Cookie{Name: "notes_sidebar", Value: "collapsed"})
	if body := f.draw(t, "home", f.Page(r, "", "Home")); !strings.Contains(body, `<div id="main-layout" class="sidebar-collapsed">`) {
		t.Error("the cookie left the sidebar open")
	}
	if !SidebarCollapsed(r, "notes") || SidebarCollapsed(r, "other") {
		t.Error("the cookie is not the app's own")
	}
}

func TestSettingsListTheSectionsInOrder(t *testing.T) {
	f := frameFixture(t, func(o *Options[testConfig]) { o.Tokens.Created = "" })
	r := httptest.NewRequest("GET", "/settings", nil)
	data := f.Page(r, "settings", "Settings").Map()
	data["Settings"] = f.SettingsPage(r,
		Section{ID: "notes", Title: "Notes", CountID: "notes-count", Count: 2, Template: "notes_section"},
		Section{ID: "auth", Title: "Authentication", Template: AuthTemplate},
		Section{ID: "themes", Title: "Themes", Template: ThemesTemplate})
	body := f.draw(t, "shell/settings", data)
	wantInOrder(t, body, `<div class="settings-shell">`, `<a href="#notes">Notes<span id="notes-count" class="nav-count"> (2)</span></a>`,
		`<a href="#auth">Authentication</a>`, `<a href="#themes">Themes</a>`, `<main id="content" class="settings-content">`,
		`<section id="notes">notes of notes</section>`, `<section id="auth"`, `talk to notes.`, `<div id="new-token"></div>`,
		`hx-target="#new-token"`, `<section id="themes"`, `/settings/themes/dark/preview`, `</main>`, `<footer id="footer">`)
	if strings.Contains(body, "#desktop") {
		t.Error("the desktop section shows outside the desktop profile")
	}
}

func TestTheFrameServesItsOwnSheetAndScript(t *testing.T) {
	h := frameFixture(t, nil).handler()
	for path, kind := range map[string]string{"/static/shell/shell.css": "text/css", "/static/shell/shell.js": "text/javascript", "/static/shell/preview.css": "text/css"} {
		w := serve(h, "GET", path+"?v=v1", nil, nil)
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), kind) || w.Header().Get("Cache-Control") != "max-age=31536000, immutable" {
			t.Errorf("%s = %d %q %q", path, w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
		}
	}
}

func TestTheNotFoundPageTakesTheAppsWords(t *testing.T) {
	var f *fixture
	f = frameFixture(t, func(o *Options[testConfig]) {
		o.Frame.NotFound = NotFoundText{Hint: "No note here.", Back: "notes", Chord: "g n"}
		o.NotFound = NotFound{Data: func(r *http.Request) any { return f.Page(r, "", "Not found") }}
	})
	w := serve(f.handler(), "GET", "/nothing", nil, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("code = %d", w.Code)
	}
	wantInOrder(t, w.Body.String(), `<main id="content">`, `No note here.`, `Back to notes`, `<kbd>g</kbd> <kbd>n</kbd>`, `</main>`)
}

func TestTheSetupFrameCarriesTheAppsStep(t *testing.T) {
	f := frameFixture(t, nil)
	r := httptest.NewRequest("GET", "/setup", nil)
	d := Setup{Page: f.Page(r, "", "notes setup"), Port: "9000"}
	wantInOrder(t, f.draw(t, "shell/setup", d), `data-app="notes"`, `/static/shell/shell.js`, `name="_csrf"`,
		`<h2>Where are your notes?</h2>`, `<h2>Who can open notes?</h2>`, `http://localhost:9000`, `Open notes`)
}

func TestARefusedTokenNameLeavesTheNewTokensAlone(t *testing.T) {
	for _, inline := range []bool{true, false} {
		f := frameFixture(t, func(o *Options[testConfig]) {
			if inline {
				o.Tokens.Created = ""
			}
		})
		w := serve(f.handler(), "POST", "/settings/auth/tokens", f.anonForm(url.Values{"name": {" "}}), htmx)
		target := ""
		if inline {
			target = "#action-flash"
		}
		if w.Header().Get("HX-Retarget") != target || !strings.Contains(w.Body.String(), "flash-err") || len(f.Conf.Current().Auth.Tokens) != 0 {
			t.Errorf("inline %v: retarget %q, body %q", inline, w.Header().Get("HX-Retarget"), w.Body.String())
		}
	}
}

func TestParseLayersDefineAgainInOrder(t *testing.T) {
	library := fstest.MapFS{"lib.html": {Data: []byte(`{{define "slot/nav"}}library{{end}}{{define "item"}}library item{{end}}`)}}
	own := fstest.MapFS{"own.html": {Data: []byte(`{{define "item"}}app item{{end}}`)}}
	tmpl, err := Parse(webui.Funcs("v1"), Layer{library, []string{"*.html"}}, Layer{own, []string{"*.html"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"slot/nav": "library", "item": "app item", "slot/keys": ""} {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, name, nil); err != nil {
			t.Fatal(err)
		}
		if buf.String() != want {
			t.Errorf("%s = %q, want %q", name, buf.String(), want)
		}
	}
}
