package shell

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire"
)

// Wrap puts the frame's middleware around inner: the CSRF guard, the form
// limit, the first-run gate, the session gate, the host check, the frame
// headers and the request log, from the inside out.
func (s *Server[C]) Wrap(inner http.Handler) http.Handler {
	h := s.Sessions.Guard(inner, s.o.CSRFExempt)
	if s.o.MaxFormBytes > 0 {
		h = limitFormBody(h, s.o.MaxFormBytes)
	}
	h = s.setupMiddleware(h)
	h = s.Sessions.Gate(h, s.cookie(), s.authEnabled, s.isOpenPath)
	h = s.hostMiddleware(h)
	h = sameOriginFrames(h)
	return loggingMiddleware(h, s.o.Noisy, s.o.Redact)
}

func (s *Server[C]) isOpenPath(path string) bool {
	return isPublicPath(path) || isStaticPath(path) || (s.o.Open != nil && s.o.Open(path))
}

func (s *Server[C]) hostMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv := s.shared().Server
		if session.ForeignHost(r, srv.BindAddress, srv.BaseURL) {
			http.Error(w, s.o.App+" does not answer to this host name: set server.base_url to it ("+s.variable("server.base_url")+")", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOriginFrames(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

// The login page and the wizard load the theme files, and the
// single-instance check and the container healthcheck read /health's body.
func isPublicPath(path string) bool {
	switch path {
	case "/login", monwire.PathHealth, "/theme.css", "/theme.logo", "/theme.favicon":
		return true
	}
	return false
}

// apiTree holds every version of an app's API: a client there reads JSON.
const apiTree = "/api/"

func isStaticPath(path string) bool { return strings.HasPrefix(path, "/static/") }

func IsHTMXRequest(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// SameOriginReferer keeps a form's 303 from following a forged Referer
// off-site or into a javascript: URL.
func SameOriginReferer(r *http.Request) string {
	ref := r.Referer()
	if ref == "" {
		return "/"
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "/"
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return "/"
	}
	if u.Host != "" && u.Host != r.Host {
		return "/"
	}
	return ref
}

// The form parse in the CSRF check reads the body before the token is
// checked, and /login reaches it signed out.
func limitFormBody(next http.Handler, limit int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, apiTree) {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server[C]) SetupPending() bool {
	return s.Desktop && !*s.shared().SetupDone
}

func (s *Server[C]) setupMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.SetupPending() || s.setupExempt(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if IsHTMXRequest(r) {
			w.Header().Set("HX-Redirect", "/setup")
			w.WriteHeader(http.StatusOK)
			return
		}
		// An API client would take the wizard's HTML 200 for an answer, so
		// it gets a JSON refusal its browser lets it read. A preflight goes
		// through, or the browser would not send the request at all.
		if strings.HasPrefix(r.URL.Path, apiTree) {
			if r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			if s.o.CORS != nil {
				s.o.CORS(w, r)
			}
			httpx.WriteError(w, http.StatusConflict, monwire.CodeSetupRequired, s.o.SetupRefusal)
			return
		}
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
	})
}

func (s *Server[C]) setupExempt(path string) bool {
	switch path {
	case monwire.PathHealth, "/setup", "/internal/browse":
		return true
	}
	if strings.HasPrefix(path, "/theme.mascot/") {
		return true
	}
	if s.o.SetupExempt != nil && s.o.SetupExempt(path) {
		return true
	}
	// With auth on, the session gate sends /setup to /login, so gating
	// the login here would loop.
	return s.isOpenPath(path)
}

// Stamped by the outermost middleware so the footer's load time covers
// the whole chain.
type requestStartKey struct{}

func requestStart(ctx context.Context) time.Time {
	if t, ok := ctx.Value(requestStartKey{}).(time.Time); ok {
		return t
	}
	return time.Time{}
}

// A line break in a path would start a line of the log.
func oneLine(path string) string {
	if !strings.ContainsFunc(path, unicode.IsControl) {
		return path
	}
	return (&url.URL{Path: path}).EscapedPath()
}

func loggingMiddleware(next http.Handler, noisy func(*http.Request) bool, redact func(string) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), requestStartKey{}, time.Now()))
		path := r.URL.Path
		if redact != nil {
			path = redact(path)
		}
		path = oneLine(path)
		if noisy != nil && noisy(r) {
			logx.Debugf("%s %s", r.Method, path)
		} else {
			logx.Infof("%s %s", r.Method, path)
		}
		next.ServeHTTP(w, r)
	})
}
