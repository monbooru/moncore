package theme

import (
	"cmp"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Set is an app's set of themes: its built-ins, the folder installed
// ones live in and the name its config picks.
type Set struct {
	Builtin []Theme
	// Art is where a built-in's logo, tab icon and drawings are served.
	Art map[string]string
	// Faces are the drawings the app shows.
	Faces []string
	// FS holds the built-ins' files.
	FS fs.FS
	// Own is the color-scheme of the app's own sheet.
	Own string
	// Version versions the URLs of the bundled art.
	Version string
	Dir     func() string
	Name    func() string
	// Cache sets how an installed theme's file is cached; kind names the route.
	Cache func(w http.ResponseWriter, t Theme, path, kind string)
	Log   func(Note)

	mu        sync.Mutex
	warned    string
	lastNotes string
}

type Cluster struct {
	Names  []string
	Active string
	// Removable are the installed themes that may go: not bundled, not in use.
	Removable map[string]bool
}

func (ts *Set) List() []Theme {
	themes, notes := List(ts.Builtin, ts.Dir())
	ts.notesOnce(notes)
	return themes
}

// Active falls back on the first built-in, warning once, when the
// configured name matches nothing listed.
func (ts *Set) Active() Theme {
	if strings.TrimSpace(ts.Name()) == "" {
		return ts.Builtin[0]
	}
	return ts.ActiveIn(ts.List())
}

func (ts *Set) ActiveIn(themes []Theme) Theme {
	name := strings.TrimSpace(ts.Name())
	t, found := Find(themes, name)
	if !found {
		ts.warnOnce(name)
	}
	return t
}

func (ts *Set) Cluster() Cluster {
	themes := ts.List()
	names := make([]string, 0, len(themes))
	active := cmp.Or(ts.ActiveIn(themes).Name, ts.Builtin[0].Name)
	removable := map[string]bool{}
	for _, t := range themes {
		names = append(names, t.Name)
		if t.Name != active && !slices.ContainsFunc(ts.Builtin, func(b Theme) bool { return b.Name == t.Name }) {
			removable[t.Name] = true
		}
	}
	return Cluster{Names: names, Active: active, Removable: removable}
}

// ServeNamed serves the theme name's sheet or logo for its preview; a theme
// with no sheet, the first built-in, answers an empty one.
func (ts *Set) ServeNamed(w http.ResponseWriter, r *http.Request, name, file string) {
	t, found := Find(ts.List(), name)
	switch {
	case !found:
		http.NotFound(w, r)
	case file == "theme.css" && t.Path == "":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case file == "theme.css":
		ts.serve(w, r, t, t.Path, "theme")
	case file == "logo.png":
		ts.serve(w, r, t, t.Logo, "themelogo")
	default:
		http.NotFound(w, r)
	}
}

// PreviewLogo is the logo a preview of t shows, base serving an installed
// theme's own as base+name+"/logo.png".
func (ts *Set) PreviewLogo(t Theme, base string) string {
	if t.Logo != "" && !t.Builtin {
		return base + url.PathEscape(t.Name) + "/logo.png"
	}
	return cmp.Or(ts.Art[t.Name], "/static/") + "logo.png?v=" + ts.Version
}

func (ts *Set) Remove(name string) error {
	return remove(ts.Builtin, ts.Dir(), name, cmp.Or(ts.ActiveIn(ts.List()).Name, ts.Builtin[0].Name))
}

func (ts *Set) Scheme(t Theme) string { return scheme(t, ts.FS, ts.Own) }

func (ts *Set) Mascots(t Theme) map[string]string {
	out := map[string]string{}
	for _, face := range ts.Faces {
		switch {
		case t.Mascots[face] != "":
			out[face] = "/theme.mascot/" + face
		case ts.Art[t.Name] != "":
			out[face] = ts.Art[t.Name] + "mascot-" + face + ".png"
		}
	}
	return out
}

func (ts *Set) LogoURL(t Theme) string {
	if t.Logo != "" {
		return "/theme.logo"
	}
	return cmp.Or(ts.Art[t.Name], "/static/") + "logo.png?v=" + ts.Version
}

// Versioned: browsers keep favicons outside the page cache and Firefox
// does not revalidate them, so a fixed URL keeps the first icon seen.
func (ts *Set) FaviconURL(t Theme) string {
	if t.Favicon == "" {
		return cmp.Or(ts.Art[t.Name], "/static/") + "favicon.png?v=" + ts.Version
	}
	v := url.QueryEscape(t.Name)
	if t.Builtin {
		return "/theme.favicon?v=" + v + "-" + ts.Version
	}
	if info, err := os.Stat(t.Favicon); err == nil {
		v += "-" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
	}
	return "/theme.favicon?v=" + v
}

func (ts *Set) ServeCSS(w http.ResponseWriter, r *http.Request) {
	t := ts.Active()
	ts.serve(w, r, t, t.Path, "theme")
}

func (ts *Set) ServeLogo(w http.ResponseWriter, r *http.Request) {
	t := ts.Active()
	ts.serve(w, r, t, t.Logo, "themelogo")
}

func (ts *Set) ServeFavicon(w http.ResponseWriter, r *http.Request) {
	t := ts.Active()
	ts.serve(w, r, t, t.Favicon, "themefavicon")
}

func (ts *Set) ServeMascot(w http.ResponseWriter, r *http.Request) {
	t := ts.Active()
	face := r.PathValue("face")
	ts.serve(w, r, t, t.Mascots[face], "thememascot-"+face)
}

func (ts *Set) serve(w http.ResponseWriter, r *http.Request, t Theme, path, kind string) {
	if path != "" && !t.Builtin && ts.Cache != nil {
		ts.Cache(w, t, path, kind)
	}
	serveFile(w, r, t, path, ts.FS)
}

// Every page render lists the themes, so a listing's notes are logged
// only when they differ from the last listing's.
func (ts *Set) notesOnce(notes []Note) {
	var key strings.Builder
	for _, n := range notes {
		key.WriteString(n.Text + "\n")
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if key.String() == ts.lastNotes {
		return
	}
	ts.lastNotes = key.String()
	for _, n := range notes {
		ts.Log(n)
	}
}

func (ts *Set) warnOnce(name string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.warned == name {
		return
	}
	ts.warned = name
	ts.Log(Note{Warn: true, Text: "server.theme " + strconv.Quote(name) + " is not an installed or built-in theme; the shipped look is used"})
}
