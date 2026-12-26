package shell

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type notesSetup struct {
	Setup
	Folder string
}

func setupFixture(t *testing.T, edit func(*Options[testConfig])) *fixture {
	t.Helper()
	home := t.TempDir()
	for _, v := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(v, home)
	}
	var f *fixture
	f = frameFixture(t, func(o *Options[testConfig]) {
		o.Profile.Active = true
		o.NotFound.Data = func(r *http.Request) any { return f.Page(r, "", "Not found") }
		if edit != nil {
			edit(o)
		}
	})
	if err := f.WithConfig(func(c *testConfig) error { c.SetupDone = false; return nil }); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) submitSetup(t *testing.T, form url.Values, edit func(*http.Request)) (int, string, string) {
	t.Helper()
	w := serve(f.handler(), "POST", "/setup", f.anonForm(form), edit)
	return w.Code, w.Header().Get("Location"), w.Body.String()
}

func fromAnotherComputer(r *http.Request) { r.RemoteAddr = "192.0.2.7:4000" }

func TestTheFirstRunSavesWhoCanOpenTheApp(t *testing.T) {
	f := setupFixture(t, nil)
	w := serve(f.handler(), "GET", "/setup", nil, nil)
	wantInOrder(t, w.Body.String(), "<title>Notes setup</title>", `value="local" checked`, "http://localhost:9000")
	if code, to, body := f.submitSetup(t, url.Values{"reach": {"lan"}}, nil); code != http.StatusSeeOther || to != "/" {
		t.Fatalf("submit = %d %q\n%s", code, to, body)
	}
	file, err := f.o.Settings.Read(f.path, "")
	if err != nil {
		t.Fatal(err)
	}
	if !file.SetupDone || file.Server.BindAddress != "0.0.0.0:9000" || f.SetupPending() {
		t.Errorf("after the first run: done %v, bind %q, pending %v", file.SetupDone, file.Server.BindAddress, f.SetupPending())
	}
	if w := serve(f.handler(), "GET", "/setup", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("the page once done = %d", w.Code)
	}
}

func TestAFirstRunFromAnotherComputerIsRefused(t *testing.T) {
	f := setupFixture(t, nil)
	if code, _, body := f.submitSetup(t, url.Values{"reach": {"lan"}}, fromAnotherComputer); code != http.StatusNotFound || body != "404 page not found\n" {
		t.Errorf("refusal = %d\n%s", code, body)
	}
	if !f.SetupPending() || f.Conf.Current().Server.BindAddress != "127.0.0.1:9000" {
		t.Error("a refused first run was saved")
	}
}

func TestAnAddressSetByTheEnvironmentStaysThroughTheFirstRun(t *testing.T) {
	t.Setenv("NOTES_SERVER_BIND_ADDRESS", "127.0.0.1:9000")
	f := setupFixture(t, nil)
	if w := serve(f.handler(), "GET", "/setup", nil, nil); !strings.Contains(w.Body.String(), "Set by NOTES_SERVER_BIND_ADDRESS in the environment.") {
		t.Errorf("the page does not name the variable:\n%s", w.Body.String())
	}
	if code, _, _ := f.submitSetup(t, url.Values{"reach": {"lan"}}, nil); code != http.StatusSeeOther {
		t.Fatalf("submit = %d", code)
	}
	if bind := f.Conf.Current().Server.BindAddress; bind != "127.0.0.1:9000" {
		t.Errorf("bind %q, want the variable's", bind)
	}
}

func TestTheAppsStepRunsAroundTheSave(t *testing.T) {
	var done []string
	f := setupFixture(t, func(o *Options[testConfig]) {
		o.FirstRun = FirstRun[testConfig]{
			New:  func(c *testConfig) SetupForm { return &notesSetup{Folder: c.Notes} },
			Read: func(r *http.Request) SetupForm { return &notesSetup{Folder: r.FormValue("folder")} },
			Draw: func(r *http.Request, f SetupForm) { f.(*notesSetup).Mascot = "/static/hello.png" },
			Before: func(f SetupForm) string {
				if f.(*notesSetup).Folder == "" {
					return "Pick a folder."
				}
				return ""
			},
			Save: func(c *testConfig, f SetupForm) { c.Notes = f.(*notesSetup).Folder },
			Done: func(r *http.Request, f SetupForm) string {
				done = append(done, f.(*notesSetup).Folder)
				return "/notes"
			},
		}
	})
	if w := serve(f.handler(), "GET", "/setup", nil, nil); !strings.Contains(w.Body.String(), `src="/static/hello.png"`) {
		t.Errorf("the page lost the app's drawing:\n%s", w.Body.String())
	}
	if code, _, body := f.submitSetup(t, url.Values{"reach": {"lan"}}, nil); code != http.StatusOK || !strings.Contains(body, "Pick a folder.") || !strings.Contains(body, `value="lan" checked`) {
		t.Errorf("a refused step = %d\n%s", code, body)
	}
	if !f.SetupPending() || len(done) != 0 {
		t.Fatal("a refused step went on")
	}
	if code, to, _ := f.submitSetup(t, url.Values{"reach": {"local"}, "folder": {"/notes"}}, nil); code != http.StatusSeeOther || to != "/notes" {
		t.Errorf("submit = %d %q", code, to)
	}
	if f.Conf.Current().Notes != "/notes" || len(done) != 1 {
		t.Errorf("notes %q, done %v", f.Conf.Current().Notes, done)
	}
}

func TestAFirstRunWithOneOfNewAndReadTakesItForTheOther(t *testing.T) {
	draw := func(r *http.Request, f SetupForm) {
		f.(*notesSetup).Mascot = "/static/" + f.(*notesSetup).Folder + ".png"
	}
	save := func(c *testConfig, f SetupForm) { c.Notes = f.(*notesSetup).Folder }
	for _, c := range []struct {
		name string
		run  FirstRun[testConfig]
		want string
	}{
		{"read alone", FirstRun[testConfig]{Read: func(r *http.Request) SetupForm { return &notesSetup{Folder: r.FormValue("folder")} }, Draw: draw, Save: save}, "/given"},
		{"new alone", FirstRun[testConfig]{New: func(c *testConfig) SetupForm { return &notesSetup{Folder: "kept"} }, Draw: draw, Save: save}, "kept"},
	} {
		f := setupFixture(t, func(o *Options[testConfig]) { o.FirstRun = c.run })
		if w := serve(f.handler(), "GET", "/setup", nil, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `src="/static/`) {
			t.Errorf("%s: page = %d\n%s", c.name, w.Code, w.Body.String())
		}
		if code, _, body := f.submitSetup(t, url.Values{"reach": {"local"}, "folder": {"/given"}}, nil); code != http.StatusSeeOther {
			t.Errorf("%s: submit = %d\n%s", c.name, code, body)
		}
		if got := f.Conf.Current().Notes; got != c.want {
			t.Errorf("%s: saved %q, want %q", c.name, got, c.want)
		}
	}
}
