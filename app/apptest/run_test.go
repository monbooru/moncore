package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/monbooru/moncore/app"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

const runAs = "APPTEST_PORT"

func TestMain(m *testing.M) {
	if port := os.Getenv(runAs); port != "" {
		app.Run(describe(port))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type instance struct {
	cmd  *exec.Cmd
	out  *lockedBuffer
	done chan struct{}
	err  error
}

type home struct {
	dir, port string
}

func newHome(t *testing.T) home {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()
	return home{dir: t.TempDir(), port: port}
}

func (h home) base() string { return "http://127.0.0.1:" + h.port }

func (h home) configPath() string { return filepath.Join(h.dir, "config", name, name+".toml") }

func (h home) command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(),
		runAs+"="+h.port,
		"HOME="+h.dir,
		"XDG_CONFIG_HOME="+filepath.Join(h.dir, "config"),
		"XDG_DATA_HOME="+filepath.Join(h.dir, "data"),
		"NOTES_LOG_LEVEL=info",
	)
	return cmd
}

func (h home) start(t *testing.T) *instance {
	t.Helper()
	in := &instance{cmd: h.command("-desktop", "-no-browser"), out: &lockedBuffer{}, done: make(chan struct{})}
	in.cmd.Stdout, in.cmd.Stderr = in.out, in.out
	if err := in.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		in.err = in.cmd.Wait()
		close(in.done)
	}()
	t.Cleanup(func() {
		select {
		case <-in.done:
		default:
			_ = in.cmd.Process.Kill()
			<-in.done
		}
	})
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		select {
		case <-in.done:
			t.Fatalf("the app stopped at start: %v\n%s", in.err, in.out)
		default:
		}
		if resp, err := http.Get(h.base() + monwire.PathHealth); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return in
			}
		}
	}
	t.Fatalf("the app did not answer\n%s", in.out)
	return nil
}

func (in *instance) stop(t *testing.T) {
	t.Helper()
	if err := in.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-in.done:
	case <-time.After(15 * time.Second):
		t.Fatalf("the app outlived its drain\n%s", in.out)
	}
	if in.err != nil {
		t.Fatalf("the app stopped with %v\n%s", in.err, in.out)
	}
	if !strings.Contains(in.out.String(), "shutting down...") {
		t.Errorf("the log has no stop line\n%s", in.out)
	}
}

const notCovered = "program not built with -cover\n"

func (h home) run(t *testing.T, args ...string) (string, int) {
	t.Helper()
	out, err := h.command(args...).CombinedOutput()
	code := 0
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(out), notCovered, "", 1), code
}

type browser struct {
	t    *testing.T
	base string
	c    *http.Client
	csrf string
}

var csrfRe = regexp.MustCompile(`name="(?:csrf-token" content|_csrf" value)="([^"]+)"`)

func newBrowser(t *testing.T, base string) *browser {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{t: t, base: base, c: &http.Client{
		Jar:           jar,
		Transport:     &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (b *browser) do(method, path string, form url.Values, edit func(*http.Request)) (*http.Response, string) {
	b.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r, err := http.NewRequest(method, b.base+path, body)
	if err != nil {
		b.t.Fatal(err)
	}
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method != http.MethodGet && b.csrf != "" {
		r.Header.Set("X-CSRF-Token", b.csrf)
	}
	if edit != nil {
		edit(r)
	}
	resp, err := b.c.Do(r)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	if m := csrfRe.FindSubmatch(raw); m != nil {
		b.csrf = string(m[1])
	}
	return resp, string(raw)
}

func (b *browser) want(method, path string, form url.Values, status int, has ...string) *http.Response {
	b.t.Helper()
	resp, body := b.do(method, path, form, func(r *http.Request) {
		if method != http.MethodGet {
			r.Header.Set("HX-Request", "true")
		}
	})
	if resp.StatusCode != status {
		b.t.Fatalf("%s %s = %d, want %d\n%s", method, path, resp.StatusCode, status, body)
	}
	for _, s := range has {
		if !strings.Contains(body, s) {
			b.t.Fatalf("%s %s does not hold %q\n%s", method, path, s, body)
		}
	}
	return resp
}

func (b *browser) redirect(method, path string, form url.Values, to string) {
	b.t.Helper()
	resp, body := b.do(method, path, form, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != to {
		b.t.Fatalf("%s %s = %d %q, want a redirect to %q\n%s", method, path, resp.StatusCode, resp.Header.Get("Location"), to, body)
	}
}

func (h home) file(t *testing.T) *settings {
	t.Helper()
	c, err := loader(h.port).Read(h.configPath(), "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type stubPeer struct {
	mu      sync.Mutex
	offered pair.Request
}

func (p *stubPeer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+pair.PathRequest, func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&p.offered)
		httpx.WriteJSON(w, http.StatusOK, pair.Accepted{RequestID: "r1", Status: pair.Pending})
	})
	mux.HandleFunc("GET "+pair.PathStatus, func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, pair.Status{Status: pair.Approved, Token: "issued-by-peer"})
	})
	return mux
}

func TestAnAppWithOnlyANameRunsOnMoncore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the desktop profile's folders are moved here through XDG")
	}
	h := newHome(t)
	in := h.start(t)
	b := newBrowser(t, h.base())

	b.redirect("GET", "/", nil, "/setup")
	resp := b.want("GET", "/api/v1/greeting", nil, http.StatusConflict, monwire.CodeSetupRequired)
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("the setup refusal carries no CORS header: %v", resp.Header)
	}
	b.want("GET", "/setup", nil, http.StatusOK, "Who can open notes?", `action="/setup"`)
	b.redirect("POST", "/setup", url.Values{"_csrf": {b.csrf}, "reach": {"local"}}, "/")
	if !h.file(t).SetupDone {
		t.Fatal("the first run did not reach the file")
	}
	b.want("GET", "/", nil, http.StatusOK, `<p id="greeting">hello</p>`)

	b.want("GET", "/settings", nil, http.StatusOK, `href="#notes"`, `href="#auth"`, `href="#themes"`, "Pair with peer")
	hand, err := os.ReadFile(h.configPath())
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(hand), `name = ""`, `name = "My notes"`, 1)
	if edited == string(hand) {
		t.Fatalf("no server.name to edit by hand in\n%s", hand)
	}
	if err := os.WriteFile(h.configPath(), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	peerSrv := &stubPeer{}
	stub := httptest.NewServer(peerSrv.handler())
	defer stub.Close()
	b.want("POST", "/settings/notes", url.Values{"greeting": {"good morning"}, "peer_url": {stub.URL}}, http.StatusOK, "Saved.")
	f := h.file(t)
	if f.Notes.Greeting != "good morning" || f.Notes.PeerURL != stub.URL {
		t.Errorf("the file holds %+v, want the page's values", f.Notes)
	}
	if f.Server.Name != "My notes" || f.Log.Level != "warn" {
		t.Errorf("the save lost the hand edit or wrote the environment: name %q, level %q", f.Server.Name, f.Log.Level)
	}

	resp = b.want("POST", "/settings/auth/password", url.Values{"new_password": {"secret"}}, http.StatusOK)
	if resp.Header.Get("HX-Refresh") != "true" {
		t.Errorf("a first password does not reload the page: %v", resp.Header)
	}
	if f := h.file(t); !f.Auth.EnablePassword || !strings.HasPrefix(f.Auth.PasswordHash, "$2") {
		t.Fatalf("the password did not reach the file: %+v", f.Auth)
	}
	b.want("GET", "/settings", nil, http.StatusOK, "<title>Settings - Notes</title>")

	stranger := newBrowser(t, h.base())
	stranger.redirect("GET", "/settings", nil, "/login?next=%2Fsettings")
	stranger.want("GET", "/login", nil, http.StatusOK)
	stranger.want("POST", "/login", url.Values{"_csrf": {stranger.csrf}, "password": {"wrong"}}, http.StatusOK, "Invalid password")
	stranger.want("POST", "/login", url.Values{"_csrf": {stranger.csrf}, "password": {"secret"}}, http.StatusOK, "before trying again")
	time.Sleep(1100 * time.Millisecond)
	stranger.redirect("POST", "/login", url.Values{"_csrf": {stranger.csrf}, "password": {"secret"}, "next": {"/settings"}}, "/settings")
	stranger.want("GET", "/settings", nil, http.StatusOK, "<title>Settings - Notes</title>")

	themes := filepath.Join(filepath.Dir(h.configPath()), "themes", "dusk")
	if err := os.MkdirAll(themes, 0o755); err != nil {
		t.Fatal(err)
	}
	const sheet = ":root{--bg:#123456}"
	if err := os.WriteFile(filepath.Join(themes, "theme.css"), []byte(sheet), 0o644); err != nil {
		t.Fatal(err)
	}
	b.want("GET", "/settings", nil, http.StatusOK, `aria-label="Use theme dusk"`)
	resp = b.want("POST", "/settings/theme", url.Values{"theme": {"dusk"}}, http.StatusNoContent)
	if resp.Header.Get("HX-Redirect") != "/settings#themes" {
		t.Errorf("a theme choice goes to %q", resp.Header.Get("HX-Redirect"))
	}
	if h.file(t).Server.Theme != "dusk" {
		t.Error("the theme did not reach the file")
	}
	b.want("GET", "/theme.css", nil, http.StatusOK, sheet)
	b.want("GET", "/settings", nil, http.StatusOK, `<link rel="stylesheet" href="/theme.css">`, `<span>dusk</span><small>in use</small>`)

	b.want("POST", "/settings/pair/connect", url.Values{}, http.StatusOK, "Waiting for peer.")
	peerSrv.mu.Lock()
	offered := peerSrv.offered
	peerSrv.mu.Unlock()
	if offered.App != name || offered.URL != h.base() || offered.PeerToken == "" {
		t.Fatalf("the peer was offered %+v", offered)
	}
	b.want("POST", "/settings/pair/poll", url.Values{}, http.StatusOK, "Paired with peer.")
	f = h.file(t)
	if f.Notes.PeerToken != "issued-by-peer" || f.Auth.Tokens.Paired(peer) == nil {
		t.Fatalf("the pairing did not reach the file: %+v %+v", f.Notes, f.Auth.Tokens)
	}
	client := pairing.Client{Base: h.base()}
	ctx := context.Background()
	if err := client.Check(ctx, offered.PeerToken, pair.Request{}); err != nil {
		t.Errorf("the token handed to the peer does not hold: %v", err)
	}

	accepted, err := client.Request(ctx, pair.Request{App: "asker", RequestedScopes: []string{monwire.ScopeRead}})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := client.Status(ctx, accepted.RequestID); err != nil || st.Status != pair.Pending {
		t.Fatalf("an unanswered offer = %+v %v", st, err)
	}
	b.want("GET", "/settings", nil, http.StatusOK, "asker wants to pair.")
	b.want("POST", "/settings/pair/"+accepted.RequestID+"/approve", url.Values{}, http.StatusOK, "Approved.")
	st, err := client.Status(ctx, accepted.RequestID)
	if err != nil || st.Status != pair.Approved || st.Token == "" {
		t.Fatalf("an approved offer = %+v %v", st, err)
	}
	if tok := h.file(t).Auth.Tokens.Paired("asker"); tok == nil || !tok.HasScope(monwire.ScopeRead) || tok.HasScope(monwire.ScopeWrite) {
		t.Fatalf("the asker's token in the file = %+v", tok)
	}
	asker := newBrowser(t, h.base())
	if resp, body := asker.do("GET", "/api/v1/greeting", nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+st.Token) }); resp.StatusCode != http.StatusOK || !strings.Contains(body, "good morning") {
		t.Errorf("the asker's token on the API = %d %s", resp.StatusCode, body)
	}
	if err := client.Remove(ctx, st.Token); err != nil {
		t.Fatal(err)
	}
	if h.file(t).Auth.Tokens.Paired("asker") != nil {
		t.Error("a removed pairing stays in the file")
	}

	in.stop(t)
	if out, code := h.run(t, "healthcheck"); code != 1 || !strings.HasPrefix(out, "healthcheck: ") {
		t.Errorf("the health check of a stopped app = %d %q", code, out)
	}

	in = h.start(t)
	b = newBrowser(t, h.base())
	b.redirect("GET", "/", nil, "/login")
	b.want("GET", "/login", nil, http.StatusOK, "<title>Login - My notes</title>")
	b.want("GET", "/theme.css", nil, http.StatusOK, sheet)
	if out, code := h.run(t, "healthcheck"); code != 0 || out != "" {
		t.Errorf("the health check of a running app = %d %q", code, out)
	}
	if out, code := h.run(t, "-desktop", "-no-browser"); code != 0 || !strings.Contains(out, "notes is already running on "+h.base()) {
		t.Errorf("a second start = %d %q, want a hand-over", code, out)
	}
	b.want("GET", monwire.PathHealth, nil, http.StatusOK, `"app":"notes"`)
	in.stop(t)
}

func TestACommandIsFoundAfterTheFlags(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{"count", "a", "-b"}, {"-version", "count", "a", "-b"}} {
		if out, code := h.run(t, args...); code != 3 || out != "2\n" {
			t.Errorf("%q = %d %q", args, code, out)
		}
	}
	if out, code := h.run(t, "-version", "frobnicate"); code != 2 || out != "notes: \"frobnicate\" is not a command\n" {
		t.Errorf("a stray word = %d %q", code, out)
	}
}

func TestTheFirstRunTakesTheSameComputerOnly(t *testing.T) {
	h := newHome(t)
	for _, v := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(v, h.dir)
	}
	a := describe(h.port)
	st := &app.Start{Build: a.Build, ConfigPath: filepath.Join(h.dir, name+".toml"), Desktop: true}
	c, err := a.Settings.Load(st.ConfigPath, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	conf := a.Settings.Provider(c)
	conf.Persist(st.ConfigPath, "")
	run, err := a.Serve(st, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer run.Close()
	handler := run.Server.Handler()
	send := func(remote string) *httptest.ResponseRecorder {
		get := httptest.NewRequest("GET", "/setup", nil)
		get.RemoteAddr, get.Host = remote, "127.0.0.1:"+h.port
		page := httptest.NewRecorder()
		handler.ServeHTTP(page, get)
		m := csrfRe.FindStringSubmatch(page.Body.String())
		if page.Code != http.StatusOK || m == nil {
			t.Fatalf("the setup page from %s = %d", remote, page.Code)
		}
		post := httptest.NewRequest("POST", "/setup", strings.NewReader(url.Values{"_csrf": {m[1]}, "reach": {"local"}}.Encode()))
		post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		post.RemoteAddr, post.Host = remote, "127.0.0.1:"+h.port
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, post)
		return w
	}
	if w := send("192.0.2.7:40000"); w.Code != http.StatusNotFound {
		t.Errorf("the first run from another computer = %d, want 404", w.Code)
	}
	if done, _ := a.Settings.Read(st.ConfigPath, ""); done.SetupDone {
		t.Fatal("a refused first run reached the file")
	}
	if w := send("127.0.0.1:40000"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("the first run from this computer = %d %q", w.Code, w.Header().Get("Location"))
	}
	if done, _ := a.Settings.Read(st.ConfigPath, ""); !done.SetupDone {
		t.Error("the first run did not reach the file")
	}
}
