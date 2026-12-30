package session

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalRequest(t *testing.T) {
	local := func() *http.Request {
		r := httptest.NewRequest("GET", "/x", nil)
		r.RemoteAddr = "127.0.0.1:54321"
		r.Host = "127.0.0.1:8455"
		return r
	}
	if !LocalRequest(local()) {
		t.Fatal("a loopback request was refused")
	}
	for _, header := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "Via"} {
		r := local()
		r.Header.Set(header, "192.168.1.20")
		if !Proxied(r) || LocalRequest(r) {
			t.Errorf("%s: a proxied request passed as the local machine", header)
		}
	}
	for header, value := range map[string]string{"Origin": "http://booru.example", "Referer": "https://booru.example/settings"} {
		r := local()
		r.Header.Set(header, value)
		if LocalRequest(r) {
			t.Errorf("%s naming another host passed as the local machine", header)
		}
	}
	for _, value := range []string{"http://127.0.0.1:8455", "http://localhost:8455/settings"} {
		r := local()
		r.Header.Set("Origin", value)
		if !LocalRequest(r) {
			t.Errorf("Origin %s was refused", value)
		}
	}
	r := local()
	r.Host = "evil.example:8455"
	if LocalRequest(r) {
		t.Error("a rebound Host passed")
	}
	r = local()
	r.Host = "localhost:8455"
	if !LocalRequest(r) {
		t.Error("localhost was refused")
	}
	r = local()
	r.RemoteAddr = "192.168.1.20:54321"
	if LocalRequest(r) {
		t.Error("a LAN peer passed")
	}
}

func TestForeignHost(t *testing.T) {
	for _, tc := range []struct {
		bind, base, host, path string
		want                   bool
	}{
		{"127.0.0.1:8455", "http://localhost:8455", "evil.example:8455", "/", true},
		{"127.0.0.1:8455", "http://localhost:8455", "evil.example:8455", "/api/v1/queue", true},
		{"127.0.0.1:8455", "http://localhost:8455", "127.0.0.1:8455", "/", false},
		{"127.0.0.1:8455", "http://localhost:8455", "localhost:8455", "/", false},
		{"127.0.0.1:8455", "http://localhost:8455", "[::1]:8455", "/", false},
		{"127.0.0.1:8455", "http://box.lan:8455", "BOX.lan:8455", "/", false},
		{"127.0.0.1:8455", "http://box.lan:8455", "box.lan", "/", false},
		{"127.0.0.1:8455", "", "box.lan:8455", "/", true},
		{"0.0.0.0:8455", "http://localhost:8455", "nas.lan:8455", "/", false},
		{"192.168.1.5:8455", "", "nas.lan:8455", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "evil.example:8455", "/", true},
		{"0.0.0.0:8455", "http://localhost:8455", "evil.example", "/settings/raw", true},
		{"0.0.0.0:8455", "http://localhost:8455", "EVIL.example.:8455", "/", true},
		{"[::]:8455", "http://localhost:8455", "evil.example:8455", "/", true},
		{"0.0.0.0:8455", "http://localhost:8455", "evil.example:8455", "/api/v1/queue", false},
		{"0.0.0.0:8455", "http://localhost:8455", "evil.example:8455", "/health", false},
		{"0.0.0.0:8455", "https://photos.example.com", "photos.example.com", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "nas", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "nas.local:8455", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "NAS.LAN.:8455", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "box.home.arpa", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "box.tailnet.ts.net:8455", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "app.localhost:8455", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "192.168.1.5:8455", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "100.64.0.1", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "[fd00::1]:8455", "/", false},
		{"0.0.0.0:8455", "http://localhost:8455", "notlan.example:8455", "/", true},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Host = tc.host
		if got := ForeignHost(r, tc.bind, tc.base); got != tc.want {
			t.Errorf("bind %s base %q Host %s path %s: ForeignHost = %v, want %v", tc.bind, tc.base, tc.host, tc.path, got, tc.want)
		}
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:8455": true,
		"[::1]:8455":     true,
		"localhost:8455": true,
		"0.0.0.0:8455":   false,
		"192.168.1.5:80": false,
		"":               false,
	}
	for in, want := range cases {
		if got := IsLoopbackAddr(in); got != want {
			t.Errorf("IsLoopbackAddr(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestAddressesFitTheCaller(t *testing.T) {
	for _, tc := range []struct{ addr, host, self, reachable string }{
		{"http://localhost:8455", "192.168.1.5:9000", "http://192.168.1.5:9000", ""},
		{"http://localhost:8455", "localhost:9000", "http://localhost:9000", "http://localhost:8455"},
		{"http://127.0.0.1:8455/", "[::1]:8455", "http://[::1]:8455", "http://127.0.0.1:8455"},
		{"https://booru.example/", "192.168.1.5:8455", "https://booru.example", "https://booru.example"},
		{"https://booru.example/app/", "localhost:8455", "https://booru.example/app", "https://booru.example/app"},
		{"https://localhost", "booru.lan", "https://booru.lan", ""},
		{"", "booru.lan:8455", "http://booru.lan:8455", ""},
		{"booru.lan:8455", "192.168.1.5:8455", "http://192.168.1.5:8455", "booru.lan:8455"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = tc.host
		if got := SelfURL(tc.addr, r); got != tc.self {
			t.Errorf("SelfURL(%q) reached at %s = %q, want %q", tc.addr, tc.host, got, tc.self)
		}
		if got := ReachableURL(tc.addr, r); got != tc.reachable {
			t.Errorf("ReachableURL(%q) reached at %s = %q, want %q", tc.addr, tc.host, got, tc.reachable)
		}
	}
}
