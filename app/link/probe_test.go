package link

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/monwire"
)

func TestPeerTeardownErrorNamesThePeer(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer peer.Close()

	err := NotifyTeardown("editor", peer.URL, "peer-secret")
	if err == nil || !strings.Contains(err.Error(), "editor") {
		t.Errorf("teardown error = %v, want it to name editor", err)
	}
	if err != nil && strings.Contains(err.Error(), monwire.AppMonloader) {
		t.Errorf("teardown error = %v, want no mention of the companion", err)
	}

	quiet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer quiet.Close()
	if err := NotifyTeardown("editor", quiet.URL, "peer-secret"); err != nil {
		t.Errorf("teardown answered 204 reported %v, want no error", err)
	}
}

func TestHealthRefusesARedirect(t *testing.T) {
	followed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if _, up := Health(t.Context(), srv.URL); up || followed {
		t.Errorf("redirected health = up %v, followed %v; want down and no second request", up, followed)
	}
}

func TestCallsToPeersTakeNoProxyFromTheEnvironment(t *testing.T) {
	for name, c := range map[string]*http.Client{"Client": Client, "SlowClient": SlowClient, "PeerClient": PeerClient(0)} {
		if tr, ok := c.Transport.(*http.Transport); !ok || tr.Proxy != nil {
			t.Errorf("%s takes a proxy", name)
		}
	}
}

func TestHealthReadsSoMuchOfAnAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"v1","status":"` + strings.Repeat("x", 1<<20) + `"}`))
	}))
	defer srv.Close()
	h, err := HealthOf(t.Context(), "editor", srv.URL, "")
	if err != nil || len(h.Status) > 64<<10 {
		t.Errorf("read %d bytes of status, %v", len(h.Status), err)
	}
}
