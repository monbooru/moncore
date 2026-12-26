package shell

import (
	"bytes"
	"embed"
	"html/template"
	"io/fs"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/moncore/webui"
)

//go:embed templates static
var embedded embed.FS

// templates are the page frame's. An app fills its slots, the slot/*
// templates, by defining them again.
var templates = mustSub(embedded, "templates")

// Static is the frame's own CSS and JS, served under /static/shell/.
var Static = mustSub(embedded, "static")

// framed is an app's static folder with the frame's in its shell/.
type framed struct{ app fs.FS }

func (f framed) Open(name string) (fs.File, error) {
	if rest, ok := strings.CutPrefix(name, "shell/"); ok {
		return Static.Open(rest)
	}
	return f.app.Open(name)
}

func mustSub(f fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// Layer is template files of an app: those of FS that match Patterns.
type Layer struct {
	FS       fs.FS
	Patterns []string
}

// Parse makes an app's template set: the base layer's, the themes', the
// frame's, then the layers in order, each free to define again what the
// ones before it define: the frame's slots, a library's own.
func Parse(funcs template.FuncMap, layers ...Layer) (*template.Template, error) {
	var t *template.Template
	all := template.FuncMap{
		"render": func(name string, data any) (template.HTML, error) {
			var buf bytes.Buffer
			err := t.ExecuteTemplate(&buf, name, data)
			return template.HTML(buf.String()), err
		},
	}
	maps.Copy(all, funcs)
	t, err := template.New("").Funcs(all).ParseFS(webui.Templates, "*.html")
	if err == nil {
		t, err = t.ParseFS(theme.Templates, "*.html")
	}
	if err == nil {
		t, err = t.ParseFS(templates, "*.html")
	}
	for _, l := range layers {
		if err == nil {
			t, err = t.ParseFS(l.FS, l.Patterns...)
		}
	}
	return t, err
}

// Frame is what the page frame shows of the app, the same on every page.
type Frame struct {
	app, manifest  string
	Version, Build string
	// RepoURL, DocURL and APIDocs are what the footer's name, help and API
	// link to; each is left out when it is "".
	RepoURL, DocURL, APIDocs string
	// Sidebar gives every page a sidebar column beside its content; a page
	// may turn it off.
	Sidebar bool
	// LogoChord and SettingsChord are the data-chord keys of the logo and
	// of the Settings link, for an app whose chords come from the page.
	LogoChord, SettingsChord string
	// StartHint says what waits while the app is closed, under Start at
	// login.
	StartHint string
	NotFound  NotFoundText
}

func (f *Frame) App() string { return f.app }

func (f *Frame) Manifest() string { return f.manifest }

// NotFoundText is the wording of the not-found page: a hint, where the
// back link goes, and the chord that goes there too.
type NotFoundText struct {
	Hint, Back, Chord, ChordFor string
}

// Page is what the frame reads on every page, the Frame's fields among
// them. An app embeds it in the data of its pages, or takes Map for pages
// that read a map.
type Page struct {
	*Frame
	Title, ActiveNav, CSRFToken string
	AuthEnabled                 bool
	Theme                       bool
	ColorScheme, AppName        string
	Logo, AppFavicon            string
	Mascot                      map[string]string
	RequestStart                time.Time
	// Sidebar starts as the Frame's, for a page to turn off. Server-rendered
	// so a navigation does not flash the column before the script runs.
	Sidebar, SidebarCollapsed bool
}

func (s *Server[C]) Page(r *http.Request, nav, title string) Page {
	t := s.Themes.Active()
	f := &s.frame
	return Page{
		Frame:            f,
		Title:            title,
		ActiveNav:        nav,
		CSRFToken:        s.Sessions.CSRFToken(session.FromContext(r.Context())),
		AuthEnabled:      s.authEnabled(),
		Theme:            t.Path != "",
		ColorScheme:      s.Themes.Scheme(t),
		AppName:          s.AppName(),
		Logo:             s.Themes.LogoURL(t),
		AppFavicon:       s.Themes.FaviconURL(t),
		Mascot:           s.Themes.Mascots(t),
		RequestStart:     requestStart(r.Context()),
		Sidebar:          f.Sidebar,
		SidebarCollapsed: f.Sidebar && SidebarCollapsed(r, s.o.App),
	}
}

// Map holds the fields a template reads of p, the Frame's with them, by name.
func (p Page) Map() map[string]any {
	v := reflect.ValueOf(p)
	m := map[string]any{}
	for _, f := range reflect.VisibleFields(v.Type()) {
		if f.IsExported() {
			m[f.Name] = v.FieldByIndex(f.Index).Interface()
		}
	}
	return m
}

// SidebarCollapsed reads the cookie shell.js writes, <app>_sidebar.
func SidebarCollapsed(r *http.Request, app string) bool {
	return session.FromCookie(r, app+"_sidebar") == "collapsed"
}

// Section is one entry of the settings page: its anchor, its title in the
// list, a count beside the title, and the template that draws it with the
// page's data.
type Section struct {
	ID, Title string
	// CountID is the id of the count's element, which a fragment redraws;
	// "" shows none.
	CountID  string
	Count    int
	Template string
}

// The frame's own sections, for an app to place in its list.
const (
	AuthTemplate   = "shell/settings_auth"
	ThemesTemplate = "shell/settings_themes"
)

type Settings struct {
	Sections []Section

	DesktopProfile bool
	DesktopFolders []string
	Desktop        desktop.Integration
	DesktopPower   webui.DesktopPower

	HasPassword    bool
	PasswordPinned string
	Tokens         apitoken.List
	RevokeNotes    map[string]string
	// TokensInline shows a new token above the form, its message with it;
	// otherwise the message goes to the action flash and the token below.
	TokensInline bool

	Themes     theme.Cluster
	ThemeRoute string
}

func (s *Server[C]) SettingsPage(r *http.Request, sections ...Section) Settings {
	auth := s.shared().Auth
	tokens := slices.Clone(auth.Tokens)
	if s.o.Tokens.Shown != nil {
		tokens = s.o.Tokens.Shown(tokens)
	}
	out := Settings{
		Sections:       sections,
		DesktopProfile: s.DesktopLocal(r),
		HasPassword:    auth.PasswordHash != "",
		PasswordPinned: s.passwordPinned(),
		Tokens:         tokens,
		RevokeNotes:    s.o.Tokens.RevokeNotes,
		TokensInline:   s.o.Tokens.Created == "",
		Themes:         s.Themes.Cluster(),
		ThemeRoute:     s.o.Themes.Route,
	}
	if out.DesktopProfile {
		out.DesktopFolders = s.availableFolders()
		out.Desktop = s.desktopIntegration()
		out.DesktopPower = s.desktopPower(r)
	}
	return out
}

// Setup is what the first-run page reads: the Page, the one drawing it
// shows, and the page's own fields. The app adds its step through
// slot/setup.
type Setup struct {
	Page
	Mascot, Err          string
	LAN, Menu, Autostart bool
	Port, BindPinned     string
	Integration          desktop.Integration
}
