package shell

import (
	"net/http"
	"strings"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
)

// Mode says what a route holds while it runs.
type Mode int

const (
	// ModeRead runs under the app's ReadLock.
	ModeRead Mode = iota
	// ModeWrite: the handler takes the app's write lock itself; a read lock
	// taken at registration would deadlock it.
	ModeWrite
	// ModeFree: no lock. For routes that read none of the app's locked
	// state, wait on a peer, or stream after a locked start.
	ModeFree
)

// A pattern under /api/ goes through API, Unguarded or Mount, which take no
// other. A page route that also matches paths under /api/ answers a call there
// with the not-found page.
type Routes struct {
	mux      *http.ServeMux
	lock     func(h http.HandlerFunc) http.HandlerFunc
	guard    Guard
	notFound http.HandlerFunc
}

func (s *Server[C]) NewRoutes() *Routes {
	return &Routes{mux: http.NewServeMux(), lock: s.o.ReadLock, guard: s.apiGuard(), notFound: s.NotFoundHandler}
}

func (s *Server[C]) apiGuard() Guard {
	g := s.o.API
	if g.Tokens == nil {
		g.Tokens = func() apitoken.List { return s.shared().Auth.Tokens }
	}
	return g
}

func (rt *Routes) add(pattern string, mode Mode, h http.HandlerFunc) {
	path := patternPath(pattern)
	if strings.HasPrefix(path, apiTree) {
		panic("shell: " + pattern + " is an API route: register it through API, Unguarded or Mount")
	}
	if path == "/" || (strings.HasPrefix(path, "/{") && path != "/{$}") {
		page := h
		h = func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, apiTree) {
				rt.notFound(w, r)
				return
			}
			page(w, r)
		}
	}
	rt.handle(pattern, mode, h)
}

func (rt *Routes) Read(pattern string, h http.HandlerFunc) { rt.add(pattern, ModeRead, h) }

func (rt *Routes) Write(pattern string, h http.HandlerFunc) { rt.add(pattern, ModeWrite, h) }

func (rt *Routes) Free(pattern string, h http.HandlerFunc) { rt.add(pattern, ModeFree, h) }

// API registers a route of the app's API behind the guard of Options.API:
// a call reaches h with a token that carries scope, or the scope its method
// needs when scope is "". It runs free.
func (rt *Routes) API(pattern, scope string, h http.HandlerFunc) {
	rt.handleAPI(pattern, ModeFree, rt.guard.route(scope, h))
}

// Unguarded registers an API route the guard does not check: a public one,
// or one that checks its caller itself. It runs free.
func (rt *Routes) Unguarded(pattern string, h http.HandlerFunc) { rt.handleAPI(pattern, ModeFree, h) }

// Mount serves sub, a table of API routes of the app's own, under pattern
// in mode, through wrap when it is not nil.
func (rt *Routes) Mount(pattern string, mode Mode, sub *Routes, wrap func(http.HandlerFunc) http.HandlerFunc) {
	h := sub.ServeHTTP
	if wrap != nil {
		h = wrap(h)
	}
	rt.handleAPI(pattern, mode, h)
}

func (rt *Routes) handleAPI(pattern string, mode Mode, h http.HandlerFunc) {
	if !strings.HasPrefix(patternPath(pattern), apiTree) {
		panic("shell: " + pattern + " is not under " + apiTree)
	}
	rt.handle(pattern, mode, h)
}

func (rt *Routes) handle(pattern string, mode Mode, h http.HandlerFunc) {
	if mode == ModeRead && rt.lock != nil {
		h = rt.lock(h)
	}
	rt.mux.HandleFunc(pattern, h)
}

func (rt *Routes) ServeHTTP(w http.ResponseWriter, r *http.Request) { rt.mux.ServeHTTP(w, r) }

// patternPath is the path of a ServeMux pattern, without its method and
// host.
func patternPath(pattern string) string {
	if _, rest, ok := strings.Cut(pattern, " "); ok {
		pattern = strings.TrimLeft(rest, " \t")
	}
	if i := strings.IndexByte(pattern, '/'); i > 0 {
		return pattern[i:]
	}
	return pattern
}

// Table takes routes by mode, as Routes does.
type Table interface {
	Read(pattern string, h http.HandlerFunc)
	Write(pattern string, h http.HandlerFunc)
	Free(pattern string, h http.HandlerFunc)
}

func (s *Server[C]) Register(rt Table) {
	rt.Free("GET /static/", http.StripPrefix("/static/", webui.StaticHandler(framed{s.staticFS}, s.o.Assets)).ServeHTTP)
	rt.Free("GET /static/shared/", http.StripPrefix("/static/shared/", webui.StaticHandler(webui.Static, s.o.Assets)).ServeHTTP)
	rt.Free("GET /theme.css", s.themeCSS)
	rt.Free("GET /theme.logo", s.Themes.ServeLogo)
	rt.Free("GET /theme.favicon", s.Themes.ServeFavicon)
	rt.Free("GET /theme.mascot/{face}", s.Themes.ServeMascot)
	// Found, not permanent: the target follows the active theme.
	rt.Free("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, s.Themes.FaviconURL(s.Themes.Active()), http.StatusFound)
	})

	rt.Free("GET "+monwire.PathHealth, s.health)
	rt.Read("GET /setup", s.setupPage)
	rt.Write("POST /setup", s.setupPost)

	rt.Free("GET /login", s.loginPage)
	rt.Free("POST /login", s.loginPost)
	rt.Free("POST /logout", s.logoutPost)

	rt.Free("POST /settings/auth/password", s.settingsPasswordPost)
	rt.Free("POST /settings/auth/remove-password", s.settingsRemovePasswordPost)
	rt.Free("POST /settings/auth/tokens", s.settingsTokenCreate)
	rt.Free("DELETE /settings/auth/tokens/{id}", s.settingsTokenRevoke)
	rt.Free("GET /settings/auth/tokens/{id}/privileges", s.settingsTokenPrivilegesGet)
	rt.Free("POST /settings/auth/tokens/{id}/privileges", s.settingsTokenPrivilegesPost)

	rt.Free("GET /internal/browse", s.localOnly(s.browseDirs))
	rt.Free("POST /internal/open-folder", s.localOnly(s.openFolder))
	rt.Free("POST /settings/desktop", s.localOnly(s.settingsDesktopPost))
	rt.Free("POST /settings/quit", s.localOnly(s.settingsQuit))
	rt.Free("POST /settings/restart", s.localOnly(s.settingsRestart))
	rt.Free("GET /internal/desktop-power", s.localOnly(s.desktopPowerFragment))

	rt.Free("GET "+themePreviewBase+"{name}/{file}", s.themePreview)
	rt.Free("POST "+s.o.Themes.Route, s.settingsThemePost)
	rt.Free("POST "+s.o.Themes.Route+"/remove", s.settingsThemeRemovePost)
}

// A second start reads app to tell the app from another program on its
// port. A browser blocks a cross-origin read itself, so the app's CORS
// refuses nothing here.
func (s *Server[C]) health(w http.ResponseWriter, r *http.Request) {
	if s.o.CORS != nil {
		s.o.CORS(w, r)
	}
	h := monwire.Health{App: s.o.App, Status: "ok", Version: s.frame.Version}
	var body any = h
	if s.o.Health != nil {
		body = s.o.Health(h)
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}
