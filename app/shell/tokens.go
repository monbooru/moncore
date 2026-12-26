package shell

import (
	"cmp"
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/webui"
)

func (s *Server[C]) settingsTokenCreate(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if err := apitoken.ValidateName(name); err != nil {
		s.tokenRefused(w, err.Error())
		return
	}
	tok, secret := apitoken.New(name, s.o.Tokens.Scopes)
	if err := s.WithConfig(func(c *C) error {
		return s.o.Settings.Shared(c).Auth.Tokens.Add(tok)
	}); err != nil {
		s.tokenRefused(w, err.Error())
		return
	}
	logx.Infof("settings: API token %q created from %s", name, session.ClientIP(r))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("HX-Trigger", "token-created")
	WriteInlineFlash(w, "ok", "Token "+name+" created.")
	s.RenderTemplate(w, cmp.Or(s.o.Tokens.Created, "webui/token_created"), map[string]any{"ID": tok.ID, "Name": name, "Token": secret})
	s.RenderAuthTokensOOB(w, r)
}

// A form that lists new tokens in place keeps a refusal out of the list.
func (s *Server[C]) tokenRefused(w http.ResponseWriter, msg string) {
	if s.o.Tokens.Created == "" {
		refuseInActionFlash(w, msg)
		return
	}
	WriteInlineFlash(w, "err", msg)
}

// TokenPeer is the app a token was paired with, or "".
func (s *Server[C]) TokenPeer(id string) string {
	if t := s.shared().Auth.Tokens.ByID(id); t != nil {
		return t.Paired
	}
	return ""
}

func (s *Server[C]) settingsTokenRevoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.o.Tokens.Owned != nil && s.o.Tokens.Owned(w, r, id) {
		return
	}
	var removed bool
	var class string
	if err := s.WithConfig(func(c *C) error {
		tokens := &s.o.Settings.Shared(c).Auth.Tokens
		if t := tokens.ByID(id); t != nil {
			class = t.Class
		}
		removed = tokens.Remove(id)
		if s.o.Tokens.OnRevoke != nil {
			s.o.Tokens.OnRevoke(c)
		}
		return nil
	}); err != nil {
		WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	if !removed {
		WriteInlineFlash(w, "err", "Token not found.")
		return
	}
	logx.Infof("settings: API token %s revoked from %s", id, session.ClientIP(r))
	WriteInlineFlash(w, "ok", cmp.Or(s.o.Tokens.Revoked[class], "Token revoked."))
	s.RenderAuthTokensOOB(w, r)
}

func (s *Server[C]) RenderAuthTokensOOB(w http.ResponseWriter, r *http.Request) {
	tokens := slices.Clone(s.shared().Auth.Tokens)
	if s.o.Tokens.Shown != nil {
		tokens = s.o.Tokens.Shown(tokens)
	}
	s.RenderTemplate(w, "webui/auth_tokens", map[string]any{
		"Tokens":      tokens,
		"RevokeNotes": s.o.Tokens.RevokeNotes,
		"OOB":         true,
	})
	if s.o.Tokens.Redraw != nil {
		s.o.Tokens.Redraw(w, r)
	}
}

func (s *Server[C]) tokenManagedBy(id string) string {
	if s.o.Tokens.ManagedBy == nil {
		return ""
	}
	return s.o.Tokens.ManagedBy(id)
}

func (s *Server[C]) settingsTokenPrivilegesGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t := s.shared().Auth.Tokens.ByID(id)
	if t == nil {
		http.Error(w, "Token not found.", http.StatusNotFound)
		return
	}
	s.RenderTemplate(w, "webui/token_privileges_dialog", map[string]any{
		"ID":        id,
		"Scopes":    webui.ScopeRows(s.o.Tokens.Scopes, slices.Clone(t.Scopes), s.o.Tokens.ScopeNotes),
		"Paired":    t.Paired != "" && t.Class != apitoken.ClassPlugin,
		"ManagedBy": s.tokenManagedBy(id),
	})
}

func (s *Server[C]) settingsTokenPrivilegesPost(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	id := r.PathValue("id")
	if by := s.tokenManagedBy(id); by != "" {
		WriteInlineFlash(w, "err", "This token is managed by "+by+"; its privileges can't be changed.")
		return
	}
	if s.TokenPeer(id) != "" {
		WriteInlineFlash(w, "err", "This token is managed by a pairing; its privileges can't be changed.")
		return
	}
	scopes := apitoken.Filter(r.Form["scope"], s.o.Tokens.Scopes)
	var found bool
	if err := s.WithConfig(func(c *C) error {
		found = s.o.Settings.Shared(c).Auth.Tokens.SetScopes(id, scopes)
		return nil
	}); err != nil {
		WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	if !found {
		WriteInlineFlash(w, "err", "Token not found.")
		return
	}
	logx.Infof("settings: API token %s privileges updated from %s", id, session.ClientIP(r))
	SetDialogSavedTrigger(w, "token-saved", "token-cfg-"+id)
	s.RenderTemplate(w, "webui/token_scopes_saved", map[string]string{"ID": id, "Scopes": strings.Join(scopes, " ")})
	WriteActionFlash(w, "ok", "Token privileges saved.")
}
