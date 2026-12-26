package shell

import (
	"io/fs"
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/theme"
)

const lightDir = "static/light"

func (t Themes) withDefaults() Themes {
	if t.Builtin == nil {
		t.Builtin = []theme.Theme{{Name: "dark", Builtin: true}, {Name: "light", Builtin: true, Path: lightDir + "/theme.css"}}
		if t.Art == nil {
			t.Art = map[string]string{"dark": "/static/", "light": "/static/light/"}
		}
		if t.Seed == "" {
			t.Seed, t.SeedName = lightDir, "light"
		}
	}
	if t.Own == "" && t.FS != nil {
		sheet, _ := fs.ReadFile(t.FS, "static/main.css")
		t.Own = theme.SheetScheme(sheet, "")
	}
	return t
}

func (s *Server[C]) ThemesDir() string { return s.ConfigSubdir("themes") }

func (s *Server[C]) seedThemesDir() {
	if s.o.Themes.Seed == "" {
		return
	}
	logNotes(theme.Seed(s.o.Themes.FS, s.o.Themes.Seed, []string{"theme.css"}, s.ThemesDir(), s.o.Themes.SeedName))
}

func logNotes(notes []theme.Note) {
	for _, n := range notes {
		logNote(n)
	}
}

func logNote(n theme.Note) {
	if n.Warn {
		logx.Warnf("%s", n.Text)
	} else {
		logx.Infof("%s", n.Text)
	}
}

func (s *Server[C]) newThemes() *theme.Set {
	t := s.o.Themes
	return &theme.Set{
		Builtin: t.Builtin, Art: t.Art, Faces: t.Faces,
		FS: t.FS, Own: t.Own, Version: s.o.Assets,
		Dir: s.ThemesDir, Name: s.themeName, Log: logNote,
		Cache: t.Cache,
	}
}

func (s *Server[C]) themeName() string {
	return strings.TrimSpace(s.shared().Server.Theme)
}

// themeCSS is empty under the built-in look when the app asks, its rules
// being in the app's own sheets: a page that links it whichever theme is on
// still gets a sheet.
func (s *Server[C]) themeCSS(w http.ResponseWriter, r *http.Request) {
	if s.o.Themes.EmptyCSS && s.Themes.Active().Path == "" {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		return
	}
	s.Themes.ServeCSS(w, r)
}

// themePreviewBase is where Settings shows each installed theme, as
// <name>/preview, with its <name>/theme.css and <name>/logo.png.
const themePreviewBase = "/settings/themes/"

func (s *Server[C]) themePreview(w http.ResponseWriter, r *http.Request) {
	name, file := r.PathValue("name"), r.PathValue("file")
	if file != "preview" {
		s.Themes.ServeNamed(w, r, name, file)
		return
	}
	t, found := theme.Find(s.Themes.List(), name)
	if !found {
		http.NotFound(w, r)
		return
	}
	data := map[string]any{"Name": t.Name, "Logo": s.Themes.PreviewLogo(t, themePreviewBase), "App": s.o.App, "Sheet": "/static/main.css"}
	s.RenderTemplate(w, "theme_preview", data)
}

func (s *Server[C]) settingsThemePost(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("theme"))
	if name != "" && !slices.ContainsFunc(s.Themes.List(), func(e theme.Theme) bool { return e.Name == name }) {
		refuseInActionFlash(w, "No theme named "+name+".")
		return
	}
	if err := s.WithConfig(func(c *C) error {
		s.o.Settings.Shared(c).Server.Theme = name
		return nil
	}); err != nil {
		refuseInActionFlash(w, "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: theme set to %q", name)
	SetFlashHeader(w, "Theme set to "+s.Themes.Active().Name+".", "ok", nil)
	backToThemes(w)
	w.WriteHeader(http.StatusNoContent)
}

func backToThemes(w http.ResponseWriter) {
	w.Header().Set("HX-Redirect", "/settings#themes")
	w.Header().Set("HX-Refresh", "true")
}

func (s *Server[C]) settingsThemeRemovePost(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("theme"))
	if err := s.Themes.Remove(name); err != nil {
		refuseInActionFlash(w, "Could not remove "+name+": "+err.Error()+".")
		return
	}
	logx.Infof("settings: theme %q removed", name)
	SetFlashHeader(w, "Removed theme "+name+".", "ok", nil)
	backToThemes(w)
	w.WriteHeader(http.StatusNoContent)
}

// For a form whose own target swaps nothing, or must not take the refusal.
func refuseInActionFlash(w http.ResponseWriter, msg string) {
	w.Header().Set("HX-Retarget", "#action-flash")
	w.Header().Set("HX-Reswap", "innerHTML")
	WriteInlineFlash(w, "err", msg)
}
