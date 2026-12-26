// Package shell is the web frame of an app: its routes and middleware, login
// and tokens, first run, desktop section, themes and flashes. What differs
// between two apps comes in through Options.
package shell

import (
	"cmp"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/monwire"
)

// Desktop.LogDir is not derived from the config: the command opens the
// log before the config loads, and the data folder may point elsewhere.
type Desktop struct {
	Active bool
	LogDir string
	// App names the menu entry and the start-at-login entry, the app's own
	// name when "". A test names its own: no HOME moves the Windows one.
	App string
}

// Options is what an app tells the frame. A nil hook leaves the frame's own
// behaviour.
type Options[C any] struct {
	// App is the program's name: its cookie, its variables, its menu entry.
	App string
	// Name and Title stand for an unset server.name: Name in the page
	// chrome, Title in headings and tab titles.
	Name, Title string
	// Manifest is linked from the login page when set.
	Manifest string

	Settings   *config.Loader[C]
	Conf       *config.Provider[C]
	ConfigPath string
	Profile    Desktop

	Frame Frame

	// Templates must hold the ones Parse reads, and those the values
	// below name.
	Templates *template.Template
	// Static is served under /static/, Assets versions its URLs.
	Static fs.FS
	Assets string

	Themes Themes

	// Open adds paths anyone may load with the password on.
	Open func(path string) bool
	// SetupExempt adds paths that answer before the first run is done.
	SetupExempt func(path string) bool
	// SetupRefusal is the message an API client reads before the first
	// run is done; CORS sets the headers that let a browser read it.
	SetupRefusal string
	CORS         func(w http.ResponseWriter, r *http.Request)
	CSRFExempt   func(r *http.Request) bool
	// MaxFormBytes caps a body outside the API; 0 leaves it unlimited.
	MaxFormBytes int64
	// Noisy requests log at debug; Redact rewrites a path before it is
	// logged.
	Noisy  func(r *http.Request) bool
	Redact func(path string) string
	// ReadLock wraps every ModeRead route.
	ReadLock func(h http.HandlerFunc) http.HandlerFunc

	NotFound NotFound

	FirstRun FirstRun[C]

	// Health is the app's /health answer, made from the frame's; nil
	// answers the frame's alone.
	Health func(h monwire.Health) any

	Tokens Tokens[C]
	// API guards the routes Routes.API registers; its Tokens nil reads the
	// tokens of the settings.
	API Guard

	DesktopComment    string
	DesktopCategories string
	// FolderKinds are the folders Open folder offers; Folder says where
	// each is, and whether the app may create it.
	FolderKinds []string
	Folder      func(kind string) (dir string, ours bool)
	// FolderSub narrows a kind's folder from the request.
	FolderSub func(r *http.Request, kind, dir string) (string, error)
	// StopWarning is what a stop or a restart would cut short, or "".
	StopWarning func() string
	// Stopping gives the hint on the page a stop or a restart leaves, ""
	// for the frame's own, and a note for the log line.
	Stopping func(restart bool) (hint, note string)
}

// Themes are an app's built-in looks and where its themes are chosen.
type Themes struct {
	// Builtin nil takes the frame's two looks: dark, from the app's own
	// sheet and art, and light, from static/light/ in FS, which is seeded
	// into the themes folder so it can be edited.
	Builtin []theme.Theme
	Art     map[string]string
	Faces   []string
	FS      fs.FS
	// Own "" reads the color scheme of static/main.css in FS.
	Own string
	// Seed is a folder of FS copied at start into the themes folder, as
	// SeedName, so it can be edited.
	Seed, SeedName string
	Cache          func(w http.ResponseWriter, t theme.Theme, path, kind string)
	// EmptyCSS answers /theme.css with an empty sheet under a built-in look,
	// rather than 404.
	EmptyCSS bool
	// Route takes a choice, and Route+"/remove" a removal.
	Route string
}

// NotFound is the app's not-found page, the frame's drawn with Data and
// Frame.NotFound.
type NotFound struct {
	Data func(r *http.Request) any
	// SlashRedirect sends a path with a trailing slash to the one without.
	SlashRedirect bool
	// API answers a path under /api/ instead of the page.
	API func(w http.ResponseWriter)
}

// Tokens are the app's part in the API tokens section.
type Tokens[C any] struct {
	Scopes     []string
	ScopeNotes map[string]string
	// Created names the template drawn with a new token's ID, Name and
	// secret Token.
	Created string
	// Shown is the list the section draws, and RevokeNotes the warning a
	// revoke shows by class.
	Shown       func(apitoken.List) apitoken.List
	RevokeNotes map[string]string
	// Owned answers the revoke of a token a feature of the app holds, and
	// says whether it did.
	Owned func(w http.ResponseWriter, r *http.Request, id string) bool
	// OnRevoke runs on the settings a revoke saves; Revoked is its message
	// by class.
	OnRevoke func(c *C)
	Revoked  map[string]string
	// ManagedBy names what manages a token whose privileges cannot change.
	ManagedBy func(id string) string
	// Redraw adds what else the list's change redraws.
	Redraw func(w http.ResponseWriter, r *http.Request)
}

type Server[C any] struct {
	o     Options[C]
	frame Frame

	Conf       *config.Provider[C]
	ConfigPath string
	Sessions   *session.Store
	loginRL    *session.Backoff
	tmpl       *template.Template
	staticFS   fs.FS
	Themes     *theme.Set

	Desktop bool
	// A field so a test can run the handler without an opener popping a window.
	folderOpener func(string) error
	LogDir       string
	desktopApp   string

	done     chan struct{}
	quit     chan struct{}
	quitOnce sync.Once
	restart  atomic.Bool
}

func New[C any](o Options[C]) *Server[C] {
	o.Themes = o.Themes.withDefaults()
	s := &Server[C]{
		o:            o,
		Conf:         o.Conf,
		ConfigPath:   o.ConfigPath,
		Sessions:     session.New(),
		loginRL:      session.NewBackoff(),
		tmpl:         o.Templates,
		staticFS:     o.Static,
		Desktop:      o.Profile.Active,
		folderOpener: desktop.OpenFolder,
		LogDir:       o.Profile.LogDir,
		desktopApp:   cmp.Or(o.Profile.App, o.App),
		done:         make(chan struct{}),
		quit:         make(chan struct{}),
	}
	s.frame = o.Frame
	s.frame.app, s.frame.manifest = o.App, o.Manifest
	s.Themes = s.newThemes()
	s.seedThemesDir()
	go s.sweep()
	return s
}

func (s *Server[C]) sweep() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.Sessions.SweepExpired()
			s.loginRL.Sweep()
		case <-s.done:
			return
		}
	}
}

// Done closes when the shutdown begins.
func (s *Server[C]) Done() <-chan struct{} { return s.done }

// EndWaits begins the shutdown: a call held open for an event is answered,
// which the HTTP server would otherwise wait for.
func (s *Server[C]) EndWaits() {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
}

func (s *Server[C]) shared() config.Shared { return s.o.Settings.Shared(s.Conf.Current()) }

// App is the program's name, from the Options: the prefix of the keys the
// app's pages keep in the browser.
func (s *Server[C]) App() string { return s.o.App }

func (s *Server[C]) AppName() string { return cmp.Or(s.shared().Server.Name, s.o.Name) }

func (s *Server[C]) TitleName() string { return cmp.Or(s.shared().Server.Name, s.o.Title) }

func (s *Server[C]) authEnabled() bool { return s.shared().Auth.EnablePassword }

func (s *Server[C]) PasswordHash() string { return s.shared().Auth.PasswordHash }

func (s *Server[C]) sessionLifetimeDays() int { return s.shared().Auth.SessionLifetimeDays }

func (s *Server[C]) EnvPinned(key string) string { return s.shared().Loaded.Pinned(key) }

// The password forms write both keys, so either one pinned locks them.
func (s *Server[C]) passwordPinned() string {
	return cmp.Or(s.EnvPinned("auth.password_hash"), s.EnvPinned("auth.enable_password"))
}

func (s *Server[C]) WithConfig(fn func(*C) error) error { return s.WriteConfig(fn, false) }

// WriteConfig with keep leaves the edit live when the file cannot take it:
// for a credential that has to stop working now.
func (s *Server[C]) WriteConfig(fn func(*C) error, keep bool) error {
	update := s.Conf.Update
	if keep {
		update = s.Conf.Keep
	}
	err := update(fn)
	if saveErr := (*config.SaveError)(nil); errors.As(err, &saveErr) {
		logx.Errorf("config save: %v", err)
	}
	return err
}

// ConfigSubdir is name beside the settings file, absolute.
func (s *Server[C]) ConfigSubdir(name string) string {
	if s.ConfigPath == "" {
		return ""
	}
	dir := filepath.Join(filepath.Dir(s.ConfigPath), name)
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

func (s *Server[C]) cookie() string { return s.o.App + "_session" }

func (s *Server[C]) variable(key string) string {
	return strings.ToUpper(s.o.App) + "_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}
