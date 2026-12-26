package shell

import (
	"mime"
	"net/http"
	"strings"

	"github.com/monbooru/moncore/session"
)

// Windows registry MIME types override Go's built-ins. AddExtensionType
// loads that table first, so this wins for the app's images.
func init() {
	_ = mime.AddExtensionType(".png", "image/png")
}

func (s *Server[C]) NotFoundHandler(w http.ResponseWriter, r *http.Request) {
	nf := s.o.NotFound
	if p := strings.TrimRight(r.URL.Path, "/"); nf.SlashRedirect && p != "" && p != r.URL.Path && session.LocalPath(p) {
		if r.URL.RawQuery != "" {
			p += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, p, http.StatusMovedPermanently)
		return
	}
	if nf.API != nil && strings.HasPrefix(r.URL.Path, apiTree) {
		nf.API(w)
		return
	}
	s.RenderNotFound(w, r)
}

// RenderNotFound is for a subtree route: the mux redirects its slash-less
// form onto the slash, so the slash retry would loop.
func (s *Server[C]) RenderNotFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	s.RenderTemplate(w, "shell/notfound", s.o.NotFound.Data(r))
}
