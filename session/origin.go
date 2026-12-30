package session

import (
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/monbooru/monwire"
)

// LocalRequest is false on a proxy header, since behind a same-host proxy every peer
// is loopback, and on a non-loopback Host or a browser's Origin or Referer naming one,
// which a default proxy does not rewrite. A plain GET through such a proxy still passes.
func LocalRequest(r *http.Request) bool {
	if !IsLoopbackAddr(r.Host) {
		return false
	}
	if Proxied(r) {
		return false
	}
	for _, h := range []string{"Origin", "Referer"} {
		if v := r.Header.Get(h); v != "" && !originIsLoopback(v) {
			return false
		}
	}
	return IsLoopbackAddr(r.RemoteAddr)
}

// Proxied is whether a proxy says it passed the request on; one that adds no
// header cannot be told from a direct caller.
func Proxied(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "Via"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

func originIsLoopback(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && IsLoopbackAddr(u.Host)
}

// A page that rebinds its own name to 127.0.0.1 sends that name. A network
// bind serves LAN names too, so it refuses only a name public DNS could
// answer, and never on the API: a rebinding page holds no bearer token.
func ForeignHost(r *http.Request, bindAddr, baseURL string) bool {
	if IsLoopbackAddr(r.Host) || sameHost(r.Host, baseURL) {
		return false
	}
	if IsLoopbackAddr(bindAddr) {
		return true
	}
	return publicName(r.Host) && r.URL.Path != monwire.PathHealth && !strings.HasPrefix(r.URL.Path, monwire.PathAPI)
}

// ReachableURL is addr without its last slash, or "" when it names this
// machine and the request came to another host.
func ReachableURL(addr string, r *http.Request) string {
	if originIsLoopback(addr) && !IsLoopbackAddr(r.Host) {
		return ""
	}
	return strings.TrimRight(addr, "/")
}

// SelfURL is base_url, or the address the request came to while base_url
// names this machine: that is its default, whatever the port outside.
func SelfURL(baseURL string, r *http.Request) string {
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" && !IsLoopbackAddr(u.Host) {
		return strings.TrimRight(baseURL, "/")
	}
	scheme := "http"
	if strings.HasPrefix(baseURL, "https://") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

var privateSuffixes = []string{
	".localhost", ".local", ".lan", ".home", ".internal", ".intranet", ".corp", ".home.arpa", ".ts.net",
}

func publicName(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return false
	}
	return !slices.ContainsFunc(privateSuffixes, func(s string) bool { return strings.HasSuffix(host, s) })
}

func sameHost(host, baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	return strings.EqualFold(strings.Trim(h, "[]"), u.Hostname())
}

func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
