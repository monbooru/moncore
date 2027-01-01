package shell

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"

	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/webui"
	"golang.org/x/crypto/bcrypt"
)

func (s *Server[C]) loginPage(w http.ResponseWriter, r *http.Request) {
	if !s.authEnabled() {
		s.RenderTemplate(w, "webui/login_page", s.loginPageData(map[string]any{
			"Error":        "Password authentication is disabled. Enable it from Settings > Authentication.",
			"AuthDisabled": true,
		}))
		return
	}
	s.RenderTemplate(w, "webui/login_page", s.loginPageData(map[string]any{"Next": loginNext(r.URL.Query().Get("next"))}))
}

func loginNext(p string) string {
	if session.LocalPath(p) {
		return p
	}
	return ""
}

func (s *Server[C]) loginPageData(extra map[string]any) map[string]any {
	data := s.standalonePageData("Login - "+s.TitleName(), extra)
	data["App"] = s.o.App
	if s.o.Manifest != "" {
		data["Manifest"] = s.o.Manifest
	}
	return data
}

// standalonePageData carries every field webui/head reads, for a page drawn
// without the app's frame.
func (s *Server[C]) standalonePageData(title string, extra map[string]any) map[string]any {
	theme := s.Themes.Active()
	data := map[string]any{
		"Title":       title,
		"CSRFToken":   s.Sessions.CSRFToken(session.Anon),
		"AppName":     s.AppName(),
		"AppFavicon":  s.Themes.FaviconURL(theme),
		"Theme":       theme.Path != "",
		"ColorScheme": s.Themes.Scheme(theme),
	}
	maps.Copy(data, extra)
	return data
}

func (s *Server[C]) loginPost(w http.ResponseWriter, r *http.Request) {
	if !s.authEnabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	next := loginNext(r.FormValue("next"))
	ip := session.ClientIP(r)
	if wait := s.loginRL.Wait(ip); wait > 0 {
		logx.Warnf("login rate-limited from %s", ip)
		secs := int(math.Ceil(wait.Seconds()))
		s.RenderTemplate(w, "webui/login_page", s.loginPageData(map[string]any{
			"Error": fmt.Sprintf("Wait %d %s before trying again.", secs, webui.Plural(secs, "second", "seconds")),
			"Next":  next,
		}))
		return
	}

	password := r.FormValue("password")
	if err := bcrypt.CompareHashAndPassword(
		[]byte(s.PasswordHash()), []byte(password),
	); err != nil {
		s.loginRL.Fail(ip)
		logx.Warnf("login failed from %s", ip)
		s.RenderTemplate(w, "webui/login_page", s.loginPageData(map[string]any{
			"Error": "Invalid password",
			"Next":  next,
		}))
		return
	}
	s.loginRL.Succeed(ip)
	logx.Infof("login success from %s", ip)

	s.setSessionCookie(w, r, s.Sessions.Create(s.sessionLifetimeDays()))
	http.Redirect(w, r, cmp.Or(next, "/"), http.StatusSeeOther)
}

func (s *Server[C]) setSessionCookie(w http.ResponseWriter, r *http.Request, sessID string) {
	session.SetCookie(w, r, s.cookie(), sessID, s.sessionLifetimeDays()*86400)
}

func (s *Server[C]) logoutPost(w http.ResponseWriter, r *http.Request) {
	sessID := session.FromContext(r.Context())
	s.Sessions.Delete(sessID)
	session.SetCookie(w, r, s.cookie(), "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server[C]) renderAuthPasswordOOB(w http.ResponseWriter) {
	s.RenderTemplate(w, "webui/auth_password_section", map[string]any{
		"AuthEnabled": s.authEnabled(),
		"HasPassword": s.PasswordHash() != "",
		"OOB":         true,
	})
}

func (s *Server[C]) settingsPasswordPost(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	if v := s.passwordPinned(); v != "" {
		WriteInlineFlash(w, "err", "The password is set by "+v+" in the environment.")
		return
	}
	currentPass := r.FormValue("current_password")
	newPass := r.FormValue("new_password")
	if newPass == "" {
		WriteInlineFlash(w, "err", "New password required.")
		return
	}
	if current := s.PasswordHash(); current != "" {
		if err := bcrypt.CompareHashAndPassword([]byte(current), []byte(currentPass)); err != nil {
			WriteInlineFlash(w, "err", "Current password is incorrect.")
			return
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPass), bcrypt.DefaultCost)
	if errors.Is(err, bcrypt.ErrPasswordTooLong) {
		WriteInlineFlash(w, "err", "Password too long: 72 characters at most, fewer with accents.")
		return
	}
	if err != nil {
		WriteInlineFlash(w, "err", "Error hashing password.")
		return
	}
	wasOn := s.authEnabled()
	if err := s.WithConfig(func(c *C) error {
		auth := s.o.Settings.Shared(c).Auth
		auth.PasswordHash = string(hash)
		auth.EnablePassword = true
		return nil
	}); err != nil {
		WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: password updated from %s", session.ClientIP(r))
	if !wasOn {
		// The page's CSRF token is the anon one, so it reloads onto the new session.
		sessID := s.Sessions.Create(s.sessionLifetimeDays())
		s.Sessions.ClearExcept(sessID)
		s.setSessionCookie(w, r, sessID)
		SetFlashHeader(w, "Password updated.", "ok", nil)
		w.Header().Set("HX-Refresh", "true")
		return
	}
	s.Sessions.ClearExcept(session.FromContext(r.Context()))
	WriteInlineFlash(w, "ok", "Password updated.")
	s.renderAuthPasswordOOB(w)
}

func (s *Server[C]) settingsRemovePasswordPost(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	if v := s.passwordPinned(); v != "" {
		WriteInlineFlash(w, "err", "The password is set by "+v+" in the environment.")
		return
	}
	// Whenever a hash is set, even with the password turned off in the
	// TOML, so a file edit cannot open the remove path.
	currentPass := r.FormValue("current_password")
	if current := s.PasswordHash(); current != "" {
		if err := bcrypt.CompareHashAndPassword([]byte(current), []byte(currentPass)); err != nil {
			WriteInlineFlash(w, "err", "Current password is incorrect.")
			return
		}
	}
	if err := s.WithConfig(func(c *C) error {
		auth := s.o.Settings.Shared(c).Auth
		auth.EnablePassword = false
		auth.PasswordHash = ""
		return nil
	}); err != nil {
		WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: password removed from %s", session.ClientIP(r))
	// Old sessions would otherwise stay valid when a password is set again.
	s.Sessions.Clear()
	WriteInlineFlash(w, "ok", "Password removed. Authentication is now disabled.")
	s.renderAuthPasswordOOB(w)
}
