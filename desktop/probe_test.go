package desktop

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func probeStub(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestProbeIdentifiesOurOwnInstance(t *testing.T) {
	addr := probeStub(t, http.StatusOK, `{"app":"monbooru","status":"ok","version":"v1.19.1"}`)
	inst, found := Probe(addr, time.Second)
	if !found {
		t.Fatal("found = false against a live listener")
	}
	if inst.App != "monbooru" || inst.Version != "v1.19.1" {
		t.Errorf("got %+v", inst)
	}
}

func TestProbeReportsAStrangerOnThePort(t *testing.T) {
	addr := probeStub(t, http.StatusOK, `<html>not us</html>`)
	inst, found := Probe(addr, time.Second)
	if !found {
		t.Fatal("found = false against a live listener")
	}
	if inst.App != "" {
		t.Errorf("App = %q, want empty for a stranger", inst.App)
	}
}

func TestProbeTreatsANonSuccessAsOccupied(t *testing.T) {
	addr := probeStub(t, http.StatusUnauthorized, "")
	if _, found := Probe(addr, time.Second); !found {
		t.Error("found = false on a 401; the port is occupied either way")
	}
}

func TestProbeReportsAFreePort(t *testing.T) {
	if _, found := Probe(freeAddr(t), 500*time.Millisecond); found {
		t.Error("found = true with nothing listening")
	}
}

func TestProbeGoesDirect(t *testing.T) {
	if probeTransport.Proxy != nil {
		t.Error("an instance probe follows a proxy, which answers for a LAN address")
	}
}

func TestProbeFollowsNoRedirect(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	if inst, found := Probe(srv.Listener.Addr().String(), time.Second); !found || inst.App != "" {
		t.Errorf("a stranger that redirects reads as %+v, %v", inst, found)
	}
	if asked {
		t.Error("the redirect was followed")
	}
}
