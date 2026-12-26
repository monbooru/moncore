package desktop

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/monbooru/monwire"
)

const maxHealthBody = 4 << 10

// A proxy would answer for a LAN address and read as a running instance.
var probeTransport = &http.Transport{DisableKeepAlives: true}

// Probe reports found false only when nothing answered, the one case where
// binding is safe.
func Probe(addr string, timeout time.Duration) (inst monwire.Health, found bool) {
	client := &http.Client{Timeout: timeout, Transport: probeTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get("http://" + addr + monwire.PathHealth)
	if err != nil {
		return monwire.Health{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return monwire.Health{}, true
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHealthBody))
	if err != nil {
		return monwire.Health{}, true
	}
	_ = json.Unmarshal(body, &inst)
	return inst, true
}

func LoopbackAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
