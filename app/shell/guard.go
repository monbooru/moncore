package shell

import (
	"net/http"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire"
)

// Guard checks the calls to an app's API: the app's CORS first, so a
// browser can read a refusal, then the bearer token. The handler finds the
// token with apitoken.Of.
type Guard struct {
	Tokens func() apitoken.List
	// CORS sets a call's headers and says whether to go on; when not, it
	// has answered.
	CORS func(w http.ResponseWriter, r *http.Request) bool
	// Scope is what a method needs on a route that names none; nil asks
	// read of GET and HEAD, write of the rest.
	Scope func(method string) string
}

func (g Guard) route(scope string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.CORS != nil && !g.CORS(w, r) {
			return
		}
		need := scope
		if need == "" {
			need = g.scope(r.Method)
		}
		tok, status, code, msg := g.Tokens().Authorize(r.Header.Get("Authorization"), need)
		if status != 0 {
			httpx.WriteError(w, status, code, msg)
			return
		}
		h(w, apitoken.WithToken(r, tok))
	}
}

func (g Guard) scope(method string) string {
	if g.Scope != nil {
		return g.Scope(method)
	}
	if method == http.MethodGet || method == http.MethodHead {
		return monwire.ScopeRead
	}
	return monwire.ScopeWrite
}
