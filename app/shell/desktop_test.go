package shell

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func desktopFixture(t *testing.T, edit func(*Options[testConfig])) *fixture {
	t.Helper()
	home := t.TempDir()
	for _, v := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(v, home)
	}
	f := newFixture(t, func(o *Options[testConfig]) {
		o.Profile = Desktop{Active: true, App: "notes-test"}
		if edit != nil {
			edit(o)
		}
	})
	if err := f.WithConfig(func(c *testConfig) error { c.SetupDone = true; return nil }); err != nil {
		t.Fatal(err)
	}
	return f
}

func awaitQuit(t *testing.T, f *fixture) {
	t.Helper()
	select {
	case <-f.QuitRequested():
	case <-time.After(5 * time.Second):
		t.Fatal("QuitRequested never fired")
	}
}

func TestQuitAndRestartAnswerAPageThenStop(t *testing.T) {
	for _, restart := range []bool{false, true} {
		f := desktopFixture(t, nil)
		path, want := "/settings/quit", "Notes has stopped"
		if restart {
			path, want = "/settings/restart", "Notes is restarting"
		}
		w := serve(f.handler(), "POST", path, f.anonForm(url.Values{}), nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s = %d\n%s", path, w.Code, w.Body.String())
		}
		awaitQuit(t, f)
		if f.RestartRequested() != restart {
			t.Errorf("%s: restart requested %v", path, f.RestartRequested())
		}
	}
}

func TestQuitIsIdempotentAndKeepsAPendingRestart(t *testing.T) {
	f := desktopFixture(t, nil)
	f.requestRestart()
	f.RequestQuit()
	f.RequestQuit()
	awaitQuit(t, f)
	if !f.RestartRequested() {
		t.Error("a second quit dropped the restart")
	}
}

func TestOpenFolderCreatesTheAppsSubfolderAndOpensIt(t *testing.T) {
	root := t.TempDir()
	f := desktopFixture(t, func(o *Options[testConfig]) {
		o.FolderKinds = []string{"notes"}
		o.Folder = func(string) (string, bool) { return root, true }
		o.FolderSub = func(r *http.Request, kind, dir string) (string, error) {
			if name := r.FormValue("name"); name != "" {
				return filepath.Join(dir, name), nil
			}
			return dir, nil
		}
	})
	var opened string
	f.folderOpener = func(dir string) error { opened = dir; return nil }
	w := serve(f.handler(), "POST", "/internal/open-folder", f.anonForm(url.Values{"kind": {"notes"}, "name": {"drafts"}}), nil)
	want := filepath.Join(root, "drafts")
	if fi, err := os.Stat(want); w.Code != http.StatusOK || err != nil || !fi.IsDir() || opened != want {
		t.Errorf("open folder = %d %q, opened %q, created %v", w.Code, w.Body.String(), opened, err)
	}
	if w := serve(f.handler(), "POST", "/internal/open-folder", f.anonForm(url.Values{"kind": {"/etc"}}), nil); w.Code != http.StatusBadRequest {
		t.Errorf("an unknown kind = %d", w.Code)
	}
}

func TestOpenFolderReportsAnOpenerThatFails(t *testing.T) {
	f := desktopFixture(t, nil)
	f.folderOpener = func(string) error { return errors.New("no opener") }
	w := serve(f.handler(), "POST", "/internal/open-folder", f.anonForm(url.Values{"kind": {"config"}}), nil)
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "Could not open") {
		t.Errorf("a form = %d %q", w.Code, w.Body.String())
	}
	w = serve(f.handler(), "POST", "/internal/open-folder", f.anonForm(url.Values{"kind": {"config"}}), htmx)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `<div class="flash flash-err">Could not open`) {
		t.Errorf("htmx = %d %q", w.Code, w.Body.String())
	}
}

func TestBrowseTruncatesTheAlphabeticalHead(t *testing.T) {
	f := desktopFixture(t, nil)
	root := t.TempDir()
	for i := range maxBrowseEntries {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("a%04d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "Zebra"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := serve(f.handler(), "GET", "/internal/browse?into=x&path="+url.QueryEscape(root), nil, nil).Body.String()
	if !strings.Contains(body, "a0000/") || strings.Contains(body, "Zebra/") || !strings.Contains(body, "Only the first") {
		t.Errorf("a long listing:\n%s", body)
	}
}

func TestDesktopControlsRefuseARenamedHost(t *testing.T) {
	f := desktopFixture(t, nil)
	if err := f.WithConfig(func(c *testConfig) error { c.SetupDone = false; return nil }); err != nil {
		t.Fatal(err)
	}
	for path, h := range map[string]http.HandlerFunc{
		"/internal/browse?into=x": f.localOnly(f.browseDirs),
		"/internal/open-folder":   f.localOnly(f.openFolder),
		"/settings/quit":          f.localOnly(f.settingsQuit),
		"/settings/restart":       f.localOnly(f.settingsRestart),
		"/internal/desktop-power": f.localOnly(f.desktopPowerFragment),
		"/settings/desktop":       f.localOnly(f.settingsDesktopPost),
		"/setup":                  f.setupPost,
	} {
		r := httptest.NewRequest("POST", path, strings.NewReader("kind=config&reach=lan&tray=on"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr, r.Host = "127.0.0.1:5000", "evil.example:9000"
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, w.Code)
		}
	}
	if bind := f.Conf.Current().Server.BindAddress; bind != "127.0.0.1:9000" || !f.SetupPending() {
		t.Errorf("bind %q, pending %v: a refused first run was saved", bind, f.SetupPending())
	}
}
