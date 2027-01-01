package apptest

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing/fstest"
	"time"

	"github.com/monbooru/moncore/app"
	"github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

const (
	name    = "notes"
	version = "1.0.0"
	peer    = "peer"
)

var scopes = []string{monwire.ScopeRead, monwire.ScopeWrite}

type settings struct {
	SetupDone bool           `toml:"setup_done"`
	Server    config.Server  `toml:"server"`
	Auth      config.Auth    `toml:"auth"`
	Log       config.Log     `toml:"log"`
	Desktop   config.Desktop `toml:"desktop"`
	Notes     notes          `toml:"notes"`

	loaded config.Loaded
}

type notes struct {
	Greeting  string `toml:"greeting"`
	PeerURL   string `toml:"peer_url"`
	PeerToken string `toml:"peer_token"`
}

func loader(port string) *config.Loader[settings] {
	return &config.Loader[settings]{
		App: name,
		Defaults: func(bool) *settings {
			return &settings{
				Server: config.Server{BindAddress: "127.0.0.1:" + port},
				Auth:   config.DefaultAuth(), Log: config.DefaultLog(), Desktop: config.DefaultDesktop(),
				Notes: notes{Greeting: "hello"},
			}
		},
		Shared: func(c *settings) config.Shared {
			return config.Shared{SetupDone: &c.SetupDone, Server: &c.Server, Auth: &c.Auth, Log: &c.Log, Desktop: &c.Desktop, Loaded: &c.loaded}
		},
		Sections: []config.Section[settings]{{
			Env: func(e *config.Env[settings]) {
				config.Var(e, "notes.greeting", func(c *settings) *string { return &c.Notes.Greeting }, config.String)
			},
		}},
	}
}

func describe(port string) *app.App[settings] {
	l := loader(port)
	return &app.App[settings]{
		Name:     name,
		Build:    app.Build{Version: version},
		Port:     port,
		Settings: l,
		Commands: []app.Command{{Name: "count", Run: func(args []string) int {
			fmt.Println(len(args))
			return 3
		}}},
		DesktopSeed: func(desktop.Layout) func(*settings) {
			return func(c *settings) { c.Desktop.Tray = false }
		},
		Serve: func(st *app.Start, conf *config.Provider[settings]) (*app.Running, error) {
			s, err := newServer(st, l, conf)
			if err != nil {
				return nil, err
			}
			return &app.Running{Server: s, Close: s.EndWaits}, nil
		},
	}
}

type server struct {
	*shell.Server[settings]
	ask    *link.Ask
	answer *link.Answer
}

const templates = `
{{define "notes/home"}}{{template "shell/layout_head" .}}<main id="content"><p id="greeting">{{.Greeting}}</p></main>{{template "shell/layout_end" .}}{{end}}
{{define "notes/settings"}}<section id="notes" class="settings-section">
  {{template "webui/settings_section_header" dict "Title" "Notes"}}
  <form hx-post="/settings/notes"><input name="greeting" value="{{.Cfg.Notes.Greeting}}"><input name="peer_url" value="{{.Cfg.Notes.PeerURL}}"><button>Save</button></form>
  <form hx-post="/settings/pair/connect"><button>Pair with {{.Peer}}</button></form>
  <div id="pairing">{{with .Requests.Rows}}{{template "link/requests" $.Requests}}{{end}}</div>
</section>{{end}}
`

var static = fstest.MapFS{
	"main.css":    {Data: []byte("body{margin:0}")},
	"main.js":     {Data: []byte("")},
	"logo.png":    {Data: []byte("logo")},
	"favicon.png": {Data: []byte("icon")},
	"appicon.png": {Data: []byte("icon")},
}

func newServer(st *app.Start, l *config.Loader[settings], conf *config.Provider[settings]) (*server, error) {
	funcs := webui.Funcs(st.Build.Version)
	maps.Copy(funcs, link.Funcs)
	tmpl, err := shell.Parse(funcs, shell.Layer{FS: link.Templates, Patterns: []string{"*.html"}}, shell.Layer{FS: fstest.MapFS{"notes.html": {Data: []byte(templates)}}, Patterns: []string{"*.html"}})
	if err != nil {
		return nil, err
	}
	s := &server{}
	s.Server = shell.New(shell.Options[settings]{
		App: name, Name: name, Title: "Notes",
		Settings: l, Conf: conf, ConfigPath: st.ConfigPath,
		Profile:   shell.Desktop{Active: st.Desktop, LogDir: st.Layout.LogDir},
		Frame:     shell.Frame{Version: st.Build.Version, Build: st.Build.Label(), NotFound: shell.NotFoundText{Back: name}},
		Templates: tmpl, Static: static, Assets: st.Build.Version,
		Themes: shell.Themes{
			Builtin: []theme.Theme{{Name: "plain", Builtin: true}},
			Art:     map[string]string{"plain": "/static/"},
			FS:      static,
			Route:   "/settings/theme",
		},
		SetupRefusal: name + " is not set up yet",
		CORS:         func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Access-Control-Allow-Origin", "*") },
		NotFound:     shell.NotFound{Data: func(r *http.Request) any { return s.Page(r, "", "Not found") }},
		Tokens:       shell.Tokens[settings]{Scopes: scopes},
	})
	tokens := link.Tokens[settings]{Conf: conf}
	s.ask = &link.Ask{
		Peer:    peer,
		Request: pair.Request{App: name, RequestedScopes: scopes, Version: version},
		Base:    func() string { return s.Conf.Current().Notes.PeerURL },
		Self:    func() string { return "http://" + desktop.LoopbackAddr(s.Conf.Current().Server.BindAddress) },
		HTTP:    link.PeerClient(5 * time.Second),
		Grant:   scopes,
		Keep:    tokens.Keep(peer, func(c *settings, issued string) { c.Notes.PeerToken = issued }),
		Wanted:  func() bool { return false },
	}
	s.answer = &link.Answer{Pairs: link.NewStore(), Pairings: tokens, Admit: admit, Checks: true}
	return s, nil
}

func (s *server) Handler() http.Handler {
	rt := s.NewRoutes()
	s.Register(rt)
	rt.Free("GET /{$}", s.home)
	rt.Free("GET /settings", s.settingsPage)
	rt.Free("POST /settings/notes", s.saveNotes)
	rt.Free("POST /settings/pair/connect", s.pairConnect)
	rt.Free("POST /settings/pair/poll", s.pairPoll)
	rt.Free("POST /settings/pair/{id}/approve", s.pairApprove)
	rt.API("GET /api/v1/greeting", monwire.ScopeRead, s.greeting)
	s.answer.Register(rt)
	rt.Free("GET /", s.NotFoundHandler)
	return s.Wrap(rt)
}

func (s *server) home(w http.ResponseWriter, r *http.Request) {
	s.RenderTemplate(w, "notes/home", struct {
		shell.Page
		Greeting string
	}{s.Page(r, "home", s.TitleName()), s.Conf.Current().Notes.Greeting})
}

func (s *server) settingsPage(w http.ResponseWriter, r *http.Request) {
	requests := link.Requests{Route: "/settings/pair", Target: "pairing", Rows: s.answer.Pending(nil)}
	s.RenderTemplate(w, "shell/settings", struct {
		shell.Page
		Settings shell.Settings
		Cfg      *settings
		Peer     string
		Requests link.Requests
	}{
		Page: s.Page(r, "settings", "Settings - "+s.TitleName()),
		Settings: s.SettingsPage(r,
			shell.Section{ID: "notes", Title: "Notes", Template: "notes/settings"},
			shell.Section{ID: "auth", Title: "Authentication", Template: shell.AuthTemplate},
			shell.Section{ID: "themes", Title: "Themes", Template: shell.ThemesTemplate},
		),
		Cfg:      s.Conf.Current(),
		Peer:     peer,
		Requests: requests,
	})
}

func (s *server) saveNotes(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	greeting, peerURL := strings.TrimSpace(r.FormValue("greeting")), strings.TrimSpace(r.FormValue("peer_url"))
	if err := s.WithConfig(func(c *settings) error {
		c.Notes.Greeting, c.Notes.PeerURL = greeting, peerURL
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	shell.WriteInlineFlash(w, "ok", "Saved.")
}

func (s *server) pairConnect(w http.ResponseWriter, r *http.Request) {
	if err := s.ask.Start(r.Context()); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	shell.WriteInlineFlash(w, "ok", "Waiting for "+peer+".")
}

func (s *server) pairPoll(w http.ResponseWriter, r *http.Request) {
	att := s.ask.Current()
	if att == nil {
		shell.WriteInlineFlash(w, "err", "Nothing is waiting.")
		return
	}
	msg, out := s.ask.Claim(r.Context(), att)
	switch {
	case msg != "":
		shell.WriteInlineFlash(w, "err", msg)
	case out == pairing.Committed:
		shell.WriteInlineFlash(w, "ok", "Paired with "+peer+".")
	default:
		shell.WriteInlineFlash(w, "ok", "Waiting for "+peer+".")
	}
}

func (s *server) pairApprove(w http.ResponseWriter, r *http.Request) {
	if !s.answer.Pairs.SetState(r.PathValue("id"), pair.Approved) {
		http.NotFound(w, r)
		return
	}
	shell.WriteInlineFlash(w, "ok", "Approved.")
}

func (s *server) greeting(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"greeting": s.Conf.Current().Notes.Greeting})
}

func admit(r *http.Request, b link.Body) (link.Offer, *pairing.Refusal) {
	if !pairing.ValidApp(b.App) {
		return link.Offer{}, &pairing.Refusal{Status: http.StatusBadRequest, Code: monwire.CodeInvalidRequest, Msg: "app must match [A-Za-z0-9_-]{1,32}"}
	}
	return link.Offer{Request: pairing.Request{
		App: b.App, Source: session.ClientIP(r), Scopes: link.GrantedScopes(b.RequestedScopes, scopes),
		URL: b.URL, PeerToken: b.PeerToken, Version: b.Version,
	}}, nil
}
