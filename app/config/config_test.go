package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/monbooru/moncore/apitoken"
)

type testConfig struct {
	SetupDone bool         `toml:"setup_done"`
	Server    Server       `toml:"server"`
	Notes     notesSection `toml:"notes"`
	Auth      Auth         `toml:"auth"`
	Log       Log          `toml:"log"`
	Desktop   Desktop      `toml:"desktop"`
	Tags      []string     `toml:"tags"`

	loaded Loaded
}

type notesSection struct {
	Folder string `toml:"folder"`
	Width  int    `toml:"width"`
}

func (c *testConfig) shared() Shared {
	return Shared{SetupDone: &c.SetupDone, Server: &c.Server, Auth: &c.Auth, Log: &c.Log, Desktop: &c.Desktop, Loaded: &c.loaded}
}

func testLoader() *Loader[testConfig] {
	return &Loader[testConfig]{
		App: "notes",
		Defaults: func(portable bool) *testConfig {
			c := &testConfig{
				Server:  Server{BindAddress: "127.0.0.1:9000"},
				Notes:   notesSection{Folder: "/notes", Width: 80},
				Auth:    DefaultAuth(),
				Log:     DefaultLog(),
				Desktop: DefaultDesktop(),
				Tags:    []string{"default"},
			}
			if portable {
				c.Notes.Folder = "notes"
			}
			return c
		},
		Shared:  (*testConfig).shared,
		Clone:   func(c *testConfig) *testConfig { out := *c; return &out },
		Prepare: func(c *testConfig) { c.Tags = nil },
		Sections: []Section[testConfig]{{
			Env: func(e *Env[testConfig]) {
				Var(e, "notes.width", func(c *testConfig) *int { return &c.Notes.Width }, strconv.Atoi)
			},
			Check: func(c *testConfig) error {
				if c.Notes.Width < 0 {
					return errors.New("notes.width must not be negative")
				}
				return nil
			},
			Paths: func(c *testConfig, f func(string) string) { c.Notes.Folder = f(c.Notes.Folder) },
		}},
	}
}

func writeFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notes.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAFirstLoadWritesTheDefaultsWithTheSeed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.toml")
	c, err := testLoader().Load(path, "", func(c *testConfig) { c.Notes.Width = 100 })
	if err != nil {
		t.Fatal(err)
	}
	if c.SetupDone || c.Notes.Width != 100 {
		t.Errorf("setup_done %v width %d, want a fresh file with the seed", c.SetupDone, c.Notes.Width)
	}
	again, err := testLoader().Load(path, "", func(c *testConfig) { c.Notes.Width = 1 })
	if err != nil {
		t.Fatal(err)
	}
	if again.Notes.Width != 100 {
		t.Errorf("width %d after a second load, want the written 100: a seed only applies to a new file", again.Notes.Width)
	}
}

func TestAFileWithoutSetupDoneLoadsAsSetUp(t *testing.T) {
	c, err := testLoader().Load(writeFile(t, "[notes]\nwidth = 70\n"), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !c.SetupDone || c.Notes.Width != 70 || c.Notes.Folder != "/notes" {
		t.Errorf("got %+v, want setup done, the file's width and the default folder", c)
	}
}

func TestAListInTheFileReplacesTheDefaultOne(t *testing.T) {
	c, err := testLoader().Load(writeFile(t, "tags = [\"a\"]\n"), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Tags, ",") != "a" {
		t.Errorf("tags = %v, want [a]", c.Tags)
	}
}

func TestTheEnvironmentSetsAndPinsAKey(t *testing.T) {
	t.Setenv("NOTES_NOTES_WIDTH", "120")
	t.Setenv("NOTES_SERVER_BIND_ADDRESS", "0.0.0.0:9001")
	t.Setenv("NOTES_AUTH_SESSION_LIFETIME_DAYS", "nope")
	c, err := testLoader().Load(writeFile(t, "[notes]\nwidth = 70\n"), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Notes.Width != 120 || c.Server.BindAddress != "0.0.0.0:9001" || c.Auth.SessionLifetimeDays != 7 {
		t.Errorf("got width %d bind %q lifetime %d", c.Notes.Width, c.Server.BindAddress, c.Auth.SessionLifetimeDays)
	}
	if got := c.loaded.Pinned("notes.width"); got != "NOTES_NOTES_WIDTH" {
		t.Errorf("Pinned(notes.width) = %q", got)
	}
	if got := c.loaded.Pinned("auth.session_lifetime_days"); got != "" {
		t.Errorf("Pinned(auth.session_lifetime_days) = %q, want none for a value that does not parse", got)
	}
}

func TestTheSharedChecksNameTheApp(t *testing.T) {
	cases := map[string]string{
		"[server]\nbind_address = \"\"\n":                                "server.bind_address must not be empty",
		"[server]\nbind_address = \"nope\"\n":                            `server.bind_address "nope" is not a valid host:port`,
		"[auth]\nenable_password = true\n":                               "auth.enable_password is true but auth.password_hash is empty - run `notes -hash-password 'your-password'` and paste the result into notes.toml",
		"[auth]\nenable_password = true\npassword_hash = \"plain\"\n":    "auth.password_hash does not look like a bcrypt hash",
		"[notes]\nwidth = -1\n":                                          "notes.width must not be negative",
		"[auth]\nsession_lifetime_days = 0\n[notes]\nwidth = \"wide\"\n": "parsing config file",
	}
	for body, want := range cases {
		_, err := testLoader().Load(writeFile(t, body), "", nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", body, err, want)
		}
	}
}

func TestAPortableInstallKeepsItsPathsRelative(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.toml")
	l := testLoader()
	c, err := l.Load(path, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "notes"); c.Notes.Folder != want {
		t.Errorf("folder %q, want %q", c.Notes.Folder, want)
	}
	pr := l.Provider(c)
	pr.Persist(path, dir)
	if err := pr.Update(func(c *testConfig) error { c.Notes.Width = 90; return nil }); err != nil {
		t.Fatal(err)
	}
	var file testConfig
	if _, err := toml.DecodeFile(path, &file); err != nil {
		t.Fatal(err)
	}
	if file.Notes.Folder != "notes" || file.Notes.Width != 90 {
		t.Errorf("file holds %+v, want the relative folder and the saved width", file.Notes)
	}
}

func TestASaveKeepsAHandEditAndLeavesTheEnvironmentOut(t *testing.T) {
	path := writeFile(t, "[notes]\nwidth = 70\n")
	t.Setenv("NOTES_SERVER_BASE_URL", "http://env")
	l := testLoader()
	c, err := l.Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pr := l.Provider(c)
	pr.Persist(path, "")
	if err := os.WriteFile(path, []byte("[notes]\nwidth = 70\nfolder = \"/by/hand\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var seen []int
	pr.OnSave(func(prev, next *testConfig) { seen = append(seen, prev.Notes.Width, next.Notes.Width) })
	if err := pr.Update(func(c *testConfig) error {
		if c.loaded.Pinned("server.base_url") == "" {
			t.Error("the file layer does not know the pinned keys")
		}
		c.Notes.Width = 90
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOTES_SERVER_BASE_URL", "")
	file, err := l.Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if file.Notes.Folder != "/by/hand" || file.Notes.Width != 90 || file.Server.BaseURL != "" {
		t.Errorf("file holds %+v %q, want the hand edit, the saved width and no environment value", file.Notes, file.Server.BaseURL)
	}
	if pr.Current().Server.BaseURL != "http://env" || len(seen) != 2 || seen[0] != 70 || seen[1] != 90 {
		t.Errorf("running %q, on save %v", pr.Current().Server.BaseURL, seen)
	}
}

func TestAFileBrokenByHandRefusesASave(t *testing.T) {
	path := writeFile(t, "[notes]\nwidth = 70\n")
	l := testLoader()
	c, err := l.Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pr := l.Provider(c)
	pr.Persist(path, "")
	if err := os.WriteFile(path, []byte("[notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = pr.Update(func(c *testConfig) error { c.Notes.Width = 90; return nil })
	var saveErr *SaveError
	if !errors.As(err, &saveErr) || !strings.Contains(err.Error(), "parsing config file") {
		t.Fatalf("err %v, want a SaveError on the parse", err)
	}
	if pr.Current().Notes.Width != 70 {
		t.Errorf("running width %d, want the change dropped", pr.Current().Notes.Width)
	}
	if err := pr.Keep(func(c *testConfig) error { c.Notes.Width = 90; return nil }); !errors.As(err, &saveErr) {
		t.Fatalf("Keep err %v, want a SaveError", err)
	}
	if pr.Current().Notes.Width != 90 {
		t.Errorf("running width %d after Keep, want the change kept", pr.Current().Notes.Width)
	}
}

func TestAnEditThatFailsChangesNothing(t *testing.T) {
	path := writeFile(t, "[notes]\nwidth = 70\n")
	l := testLoader()
	c, err := l.Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pr := l.Provider(c)
	pr.Persist(path, "")
	refused := errors.New("refused")
	if err := pr.Update(func(c *testConfig) error { c.Notes.Width = 1; return refused }); !errors.Is(err, refused) {
		t.Fatalf("err %v", err)
	}
	b, _ := os.ReadFile(path)
	if pr.Current().Notes.Width != 70 || string(b) != "[notes]\nwidth = 70\n" {
		t.Errorf("running %d, file %q", pr.Current().Notes.Width, b)
	}
}

func TestAfterSaveHearsOfEachChangeOutsideItsLock(t *testing.T) {
	path := writeFile(t, "[notes]\nwidth = 70\n")
	l := testLoader()
	c, err := l.Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pr := l.Provider(c)
	pr.Persist(path, "")
	var got []error
	pr.AfterSave(func(err error) {
		got = append(got, err)
		pr.Persist(path, "")
	})
	if err := pr.Update(func(c *testConfig) error { c.Notes.Width = 80; return nil }); err != nil || len(got) != 1 || got[0] != nil {
		t.Fatalf("a save = %v, hooks %v", err, got)
	}
	if err := pr.Update(func(c *testConfig) error { return errors.New("refused") }); err == nil || len(got) != 1 {
		t.Fatalf("an edit that fails = %v, hooks %v", err, got)
	}
	if err := os.WriteFile(path, []byte("[notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(func(*testConfig) error) error{pr.Update, pr.Keep} {
		if err := change(func(c *testConfig) error { c.Notes.Width = 90; return nil }); err == nil {
			t.Fatal("a file broken by hand took a save")
		}
	}
	var saveErr *SaveError
	if len(got) != 3 || !errors.As(got[1], &saveErr) || !errors.As(got[2], &saveErr) {
		t.Errorf("hooks %v, want the two refusals", got)
	}
}

func TestAChangeLeavesTheSnapshotItReplacesAsItWas(t *testing.T) {
	l := testLoader()
	l.Clone = nil
	c := l.Defaults(false)
	c.Server.CORSOrigins = []string{"http://a"}
	c.Auth.Tokens = apitoken.List{{ID: "1", Scopes: []string{"read"}}, {ID: "2", Scopes: []string{"read"}}}
	pr := l.Provider(c)
	before := pr.Current()
	if err := pr.Update(func(c *testConfig) error {
		c.Server.CORSOrigins[0] = "http://b"
		c.Auth.Tokens[1].Scopes[0] = "write"
		c.Auth.Tokens.Remove("1")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if before.Server.CORSOrigins[0] != "http://a" || len(before.Auth.Tokens) != 2 || before.Auth.Tokens[0].ID != "1" || before.Auth.Tokens[1].Scopes[0] != "read" {
		t.Errorf("the replaced snapshot holds %v %+v", before.Server.CORSOrigins, before.Auth.Tokens)
	}
	if now := pr.Current(); len(now.Auth.Tokens) != 1 || now.Auth.Tokens[0].Scopes[0] != "write" || now.Server.CORSOrigins[0] != "http://b" {
		t.Errorf("the new snapshot holds %v %+v", now.Server.CORSOrigins, now.Auth.Tokens)
	}
}

func TestAPastedHashLosesItsSpaces(t *testing.T) {
	c, err := testLoader().Load(writeFile(t, "[auth]\nenable_password = true\npassword_hash = \" $2a$04$abc\\n\"\n"), "", nil)
	if err != nil || c.Auth.PasswordHash != "$2a$04$abc" {
		t.Errorf("hash = %q, %v", c.Auth.PasswordHash, err)
	}
}
