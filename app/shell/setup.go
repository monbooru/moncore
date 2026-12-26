package shell

import (
	"fmt"
	"net"
	"net/http"

	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
)

// SetupForm is the data of the first-run page: the frame's Setup, which it
// embeds, and the app's own fields.
type SetupForm interface{ base() *Setup }

func (d *Setup) base() *Setup { return d }

// FirstRun is the app's part in the first run. With every hook nil the page
// asks only who can open the app and how it starts.
type FirstRun[C any] struct {
	// New gives the page shown before a submit its own fields, and Read
	// takes them from a submit; either stands for the other when it is nil.
	New  func(c *C) SetupForm
	Read func(r *http.Request) SetupForm
	// Draw completes the page before it is drawn: its mascot, what it found.
	Draw func(r *http.Request, f SetupForm)
	// Before is the app's step ahead of the save: a message it gives is
	// shown on the page, and nothing is saved.
	Before func(f SetupForm) string
	// Save writes the app's fields in the change that saves the address.
	Save func(c *C, f SetupForm)
	// Done runs once the save holds, and gives where the page goes, "" for
	// the home page.
	Done func(r *http.Request, f SetupForm) string
}

// The hooks after New and Read type the form as the app's own, so the page
// and its submit take it from whichever of the two the app gives.
func (fr FirstRun[C]) form(c *C, r *http.Request, submit bool) SetupForm {
	if fr.Read != nil && (submit || fr.New == nil) {
		return fr.Read(r)
	}
	if fr.New != nil {
		return fr.New(c)
	}
	return &Setup{}
}

func (s *Server[C]) setupPage(w http.ResponseWriter, r *http.Request) {
	if !s.SetupPending() {
		s.NotFoundHandler(w, r)
		return
	}
	f := s.o.FirstRun.form(s.Conf.Current(), r, false)
	d := f.base()
	d.LAN, d.Menu, d.Autostart = !session.IsLoopbackAddr(s.shared().Server.BindAddress), true, true
	s.renderSetup(w, r, f)
}

func (s *Server[C]) renderSetup(w http.ResponseWriter, r *http.Request, f SetupForm) {
	d := f.base()
	d.Page = s.Page(r, "", s.TitleName()+" setup")
	d.Integration = s.desktopIntegration()
	_, d.Port, _ = net.SplitHostPort(s.shared().Server.BindAddress)
	d.BindPinned = s.EnvPinned("server.bind_address")
	if s.o.FirstRun.Draw != nil {
		s.o.FirstRun.Draw(r, f)
	}
	s.RenderTemplate(w, "shell/setup", f)
}

// The page posts from this computer only: it opens the app to the network.
func (s *Server[C]) setupPost(w http.ResponseWriter, r *http.Request) {
	if !s.DesktopLocal(r) || !s.SetupPending() {
		http.NotFound(w, r)
		return
	}
	if !ParseFormOK(w, r) {
		return
	}
	fr := s.o.FirstRun
	f := fr.form(s.Conf.Current(), r, true)
	d := f.base()
	d.LAN = r.FormValue("reach") == "lan"
	d.Menu = r.FormValue("menu_entry") == "on"
	d.Autostart = r.FormValue("start_at_login") == "on"
	if fr.Before != nil {
		if msg := fr.Before(f); msg != "" {
			d.Err = msg
			s.renderSetup(w, r, f)
			return
		}
	}
	// SetupDone is saved with the address, so a submit that fails midway
	// leaves the page up.
	var bind string
	err := s.WithConfig(func(c *C) error {
		if fr.Save != nil {
			fr.Save(c, f)
		}
		sh := s.o.Settings.Shared(c)
		if sh.Loaded.Pinned("server.bind_address") == "" {
			_, port, err := net.SplitHostPort(sh.Server.BindAddress)
			if err != nil {
				return fmt.Errorf("server.bind_address %q is not a host:port", sh.Server.BindAddress)
			}
			host := "127.0.0.1"
			if d.LAN {
				host = "0.0.0.0"
			}
			sh.Server.BindAddress = net.JoinHostPort(host, port)
		}
		bind = sh.Server.BindAddress
		*sh.SetupDone = true
		return nil
	})
	if err != nil {
		d.Err = "Could not save: " + err.Error()
		s.renderSetup(w, r, f)
		return
	}
	for _, failed := range s.DesktopHook().Apply(d.Menu, d.Autostart) {
		logx.Warnf("setup: could not write %s", failed)
	}
	to := "/"
	if fr.Done != nil {
		if next := fr.Done(r, f); next != "" {
			to = next
		}
	}
	logx.Infof("setup: done, reachable from %s", map[bool]string{true: "the network", false: "this computer"}[!session.IsLoopbackAddr(bind)])
	http.Redirect(w, r, to, http.StatusSeeOther)
}
