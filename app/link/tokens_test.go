package link

import (
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire/pair"
)

type peerSettings struct {
	SetupDone bool           `toml:"setup_done"`
	Server    config.Server  `toml:"server"`
	Auth      config.Auth    `toml:"auth"`
	Log       config.Log     `toml:"log"`
	Desktop   config.Desktop `toml:"desktop"`
	Issued    string         `toml:"issued"`

	loaded config.Loaded
}

func tokensOf(t *testing.T) (Tokens[peerSettings], *config.Loader[peerSettings], string) {
	t.Helper()
	l := &config.Loader[peerSettings]{
		App: "notes",
		Defaults: func(bool) *peerSettings {
			return &peerSettings{Server: config.Server{BindAddress: "127.0.0.1:9000"}, Auth: config.DefaultAuth(), Log: config.DefaultLog()}
		},
		Shared: func(c *peerSettings) config.Shared {
			return config.Shared{SetupDone: &c.SetupDone, Server: &c.Server, Auth: &c.Auth, Log: &c.Log, Desktop: &c.Desktop, Loaded: &c.loaded}
		},
	}
	path := filepath.Join(t.TempDir(), "notes.toml")
	c, err := l.Load(path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	conf := l.Provider(c)
	conf.Persist(path, "")
	return Tokens[peerSettings]{Conf: conf}, l, path
}

func storeAnswer(p Pairings) *Answer {
	return &Answer{
		Pairs:    NewStore(),
		Pairings: p,
		Admit: func(r *http.Request, b Body) (Offer, *pairing.Refusal) {
			return Offer{Request: pairing.Request{App: b.App, Source: "127.0.0.1", Scopes: b.RequestedScopes}}, nil
		},
	}
}

func TestTheTokensStoreKeepsAPairingInTheSettings(t *testing.T) {
	store, l, path := tokensOf(t)
	a := storeAnswer(store)
	pairOnce := func() string {
		_, got, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"asker","requested_scopes":["read"]}`)
		a.Pairs.SetState(got["request_id"], pair.Approved)
		_, st, _ := call(a.Status, "GET", pair.PathStatus+"?id="+got["request_id"], "", "")
		return st["token"]
	}
	first := pairOnce()
	secret := pairOnce()
	tokens := store.Conf.Current().Auth.Tokens
	if first == "" || secret == "" || len(tokens) != 1 || tokens[0].Paired != "asker" || tokens[0].Name != "asker (paired)" || !slices.Equal(tokens[0].Scopes, []string{"read"}) {
		t.Fatalf("after two pairings the settings hold %+v", tokens)
	}
	if !store.Paired("asker") || store.Holder(secret) != "asker" || store.Holder(first) != "" {
		t.Errorf("paired %v, holder %q, the replaced token's %q", store.Paired("asker"), store.Holder(secret), store.Holder(first))
	}
	if code, _, _ := call(a.Remove, "POST", pair.PathRemove, secret, ""); code != http.StatusUnauthorized {
		t.Errorf("a remove without the Bearer word = %d", code)
	}
	if code, _, _ := call(a.Remove, "POST", pair.PathRemove, "Bearer "+secret, ""); code != http.StatusOK || store.Paired("asker") {
		t.Errorf("remove = %d, still paired %v", code, store.Paired("asker"))
	}
	file, err := l.Read(path, "")
	if err != nil || len(file.Auth.Tokens) != 0 {
		t.Errorf("the file holds %+v %v after the remove", file.Auth.Tokens, err)
	}
}

func TestEachLabeledPeerHoldsATokenOfItsName(t *testing.T) {
	store, _, _ := tokensOf(t)
	for _, label := range []string{"Firefox", "Edge", "Firefox"} {
		if _, err := store.Mint(Offer{Request: pairing.Request{App: "asker", Label: label}, Labeled: true}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, tok := range store.Conf.Current().Auth.Tokens {
		got = append(got, tok.Name+" = "+tok.Paired)
	}
	if want := []string{"asker Edge (paired) = asker:Edge", "asker Firefox (paired) = asker:Firefox"}; !slices.Equal(got, want) {
		t.Errorf("tokens = %q, want %q", got, want)
	}
}

func TestKeepReplacesTheHandedTokenAndStoresTheIssuedOneTogether(t *testing.T) {
	store, _, _ := tokensOf(t)
	keep := store.Keep("peer", func(c *peerSettings, issued string) { c.Issued = issued })
	for _, name := range []string{"old", "new"} {
		if err := keep("issued-"+name, apitoken.Token{ID: name, Paired: "peer"}); err != nil {
			t.Fatal(err)
		}
	}
	c := store.Conf.Current()
	if c.Issued != "issued-new" || len(c.Auth.Tokens) != 1 || c.Auth.Tokens[0].ID != "new" {
		t.Errorf("issued %q, tokens %+v", c.Issued, c.Auth.Tokens)
	}
}

type mux map[string]http.HandlerFunc

func (m mux) Unguarded(pattern string, h http.HandlerFunc) { m[pattern] = h }

func TestAnAnswerMountsTheCheckOnlyWhenAsked(t *testing.T) {
	a := storeAnswer(nil)
	routes := mux{}
	a.Register(routes)
	if _, ok := routes["POST "+pair.PathCheck]; ok || len(routes) != 3 {
		t.Errorf("an answer that serves no check mounts %v", routes)
	}
	a.Checks = true
	a.Register(routes)
	if _, ok := routes["POST "+pair.PathCheck]; !ok {
		t.Error("the check is not mounted")
	}
	call(a.Note(func(http.ResponseWriter, *http.Request) {}), "GET", "/api/v1/x", "Bearer x", "")
}
