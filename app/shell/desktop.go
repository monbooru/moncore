package shell

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/webui"
)

// The bind address is no condition: Restart must survive the wizard's network
// choice. Callers 404 to hide it.
func (s *Server[C]) DesktopLocal(r *http.Request) bool {
	return s.Desktop && session.LocalRequest(r)
}

const maxBrowseEntries = 500

// localOnly answers 404 rather than 403, so the controls do not advertise
// themselves.
func (s *Server[C]) localOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.DesktopLocal(r) {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}
}

func (s *Server[C]) browseDirs(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	for path != "" {
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			break
		}
		parent := filepath.Dir(path)
		if parent == path || parent == "." {
			path = ""
			break
		}
		path = parent
	}
	l, ok := desktop.Browse(r.URL.Query().Get("into"), path, maxBrowseEntries)
	if !ok {
		http.Error(w, "bad target", http.StatusBadRequest)
		return
	}
	s.RenderTemplate(w, "webui/dir_picker", struct {
		desktop.Listing
		Route string
	}{l, "/internal/browse"})
}

// A kind, never a path, so no typed path reaches the launcher.
func (s *Server[C]) openFolder(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	kind := r.FormValue("kind")
	if !slices.Contains(s.o.FolderKinds, kind) {
		ExternalErr(w, r, "Unknown folder.", http.StatusBadRequest)
		return
	}
	dir, ours := s.o.Folder(kind)
	if dir != "" && s.o.FolderSub != nil {
		var err error
		if dir, err = s.o.FolderSub(r, kind, dir); err != nil {
			ExternalErr(w, r, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if dir == "" {
		ExternalErr(w, r, "That folder is not configured.", http.StatusBadRequest)
		return
	}
	if ours {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			ExternalErr(w, r, "Could not create "+dir+": "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := s.folderOpener(dir); err != nil {
		logx.Warnf("open-folder %s: %v", kind, err)
		ExternalErr(w, r, "Could not open "+dir+".", http.StatusInternalServerError)
		return
	}
	WriteInlineFlash(w, "ok", "Opened "+dir+".")
}

func (s *Server[C]) availableFolders() []string {
	out := make([]string, 0, len(s.o.FolderKinds))
	for _, kind := range s.o.FolderKinds {
		if dir, _ := s.o.Folder(kind); dir != "" {
			out = append(out, kind)
		}
	}
	return out
}

func (s *Server[C]) DesktopHook() desktop.Hook {
	icon, _ := fs.ReadFile(s.staticFS, "appicon.png")
	return desktop.Hook{
		App:        s.desktopApp,
		Name:       s.TitleName(),
		Comment:    s.o.DesktopComment,
		Categories: s.o.DesktopCategories,
		Icon:       icon,
	}
}

func (s *Server[C]) desktopIntegration() desktop.Integration {
	return s.DesktopHook().Integration(s.TrayEnabled())
}

func (s *Server[C]) TrayEnabled() bool { return s.shared().Desktop.Tray }

func (s *Server[C]) settingsDesktopPost(w http.ResponseWriter, r *http.Request) {
	if !ParseFormOK(w, r) {
		return
	}
	failures := s.DesktopHook().Apply(r.FormValue("menu_entry") == "on", r.FormValue("start_at_login") == "on")
	if desktop.TrayAvailable() {
		tray := r.FormValue("tray") == "on"
		if err := s.WithConfig(func(c *C) error {
			s.o.Settings.Shared(c).Desktop.Tray = tray
			return nil
		}); err != nil {
			failures = append(failures, "tray icon: "+err.Error())
		}
	}
	if len(failures) > 0 {
		WriteInlineFlash(w, "err", strings.Join(failures, "; "))
		return
	}
	WriteInlineFlash(w, "ok", "Saved.")
}

func (s *Server[C]) desktopPower(r *http.Request) webui.DesktopPower {
	warning := ""
	if s.o.StopWarning != nil {
		warning = s.o.StopWarning()
	}
	return webui.DesktopPower{
		Name:           s.o.App,
		PollURL:        "/internal/desktop-power",
		RestartWarning: warning,
		QuitWarning:    warning,
		CSRFToken:      s.Sessions.CSRFToken(session.FromContext(r.Context())),
	}
}

func (s *Server[C]) desktopPowerFragment(w http.ResponseWriter, r *http.Request) {
	s.RenderTemplate(w, "webui/desktop_power", s.desktopPower(r))
}

// quitDelay lets the flushed page reach the browser before the listener closes.
const quitDelay = 300 * time.Millisecond

func (s *Server[C]) settingsQuit(w http.ResponseWriter, r *http.Request) {
	s.stopAfterRender(w, map[string]any{
		"Heading": s.TitleName() + " has stopped",
		"Hint":    "You can close this tab. Start it again from the applications menu.",
	}, false, s.RequestQuit)
}

func (s *Server[C]) settingsRestart(w http.ResponseWriter, r *http.Request) {
	s.stopAfterRender(w, map[string]any{
		"Heading": s.TitleName() + " is restarting",
		"Hint":    "This page will reload automatically.",
		"Poll":    true,
	}, true, s.requestRestart)
}

func (s *Server[C]) stopAfterRender(w http.ResponseWriter, page map[string]any, restart bool, then func()) {
	verb, note := "quit", ""
	if restart {
		verb = "restart"
	}
	if s.o.Stopping != nil {
		var hint string
		if hint, note = s.o.Stopping(restart); hint != "" {
			page["Hint"] = hint
		}
	}
	heading, _ := page["Heading"].(string)
	page["App"] = s.o.App
	s.RenderTemplate(w, "webui/message_page", s.standalonePageData(heading, page))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	logx.Infof("%s requested from the UI%s", verb, note)
	go func() {
		time.Sleep(quitDelay)
		then()
	}()
}

// RequestQuit is idempotent: the shutdown posts the tray's window close,
// which quits again.
func (s *Server[C]) RequestQuit() {
	s.quitOnce.Do(func() { close(s.quit) })
}

func (s *Server[C]) requestRestart() {
	s.restart.Store(true)
	s.RequestQuit()
}

func (s *Server[C]) RestartRequested() bool { return s.restart.Load() }

// QuitRequested closes on a Quit or a Restart; RestartRequested tells
// them apart.
func (s *Server[C]) QuitRequested() <-chan struct{} { return s.quit }
