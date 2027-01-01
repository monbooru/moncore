package link

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire"
)

// DirectTransport takes no proxy from the environment, which would be
// handed a peer's tokens and files.
func DirectTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}

// NoRedirect keeps a client on the peer it called: a redirect could point at
// any host, and Go would carry the bearer token there.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func PeerClient(timeout time.Duration) *http.Client {
	return &http.Client{Transport: DirectTransport(), Timeout: timeout, CheckRedirect: NoRedirect}
}

// Direct carries every call to a peer.
var Direct = DirectTransport()

// A backstop for callers with an unbounded context: it must stay above every
// per-call deadline, or it cuts off a send the peer may still commit.
var Client = &http.Client{
	Transport:     Direct,
	Timeout:       15 * time.Second,
	CheckRedirect: NoRedirect,
}

// SlowClient backs calls whose own deadline outlasts Client's backstop.
var SlowClient = &http.Client{
	Transport:     Direct,
	Timeout:       5 * time.Minute,
	CheckRedirect: NoRedirect,
}

// A refused request, not a sign the peer is down, so a batch skips the
// row. It carries the peer's name: one peer's refusal must not read as
// another's.
type StatusError struct{ Peer, Status, Code string }

func (e StatusError) Error() string {
	if e.Code != "" {
		return e.Peer + " returned " + e.Status + " (" + e.Code + ")"
	}
	return e.Peer + " returned " + e.Status
}

func IsStatusError(err error) bool {
	var se StatusError
	return errors.As(err, &se)
}

func Health(ctx context.Context, base string) (monwire.Health, bool) {
	h, err := HealthOf(ctx, "", base, "")
	return h, err == nil
}

// HealthOf sends token when there is one, and says why app's health is none.
// A 200 with any body passes; every field is optional.
func HealthOf(ctx context.Context, app, base, token string) (monwire.Health, error) {
	var h monwire.Health
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+monwire.PathHealth, nil)
	if err != nil {
		return h, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := Client.Do(req)
	if err != nil {
		return h, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return h, StatusError{Peer: app, Status: resp.Status}
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&h)
	return h, nil
}

func reachable(ctx context.Context, base string) bool { return ReachableWith(ctx, base, "") }

func ReachableWith(ctx context.Context, base, token string) bool {
	if strings.TrimRight(base, "/") == "" {
		return false
	}
	_, err := HealthOf(ctx, "", base, token)
	return err == nil
}

const TeardownTimeout = 4 * time.Second

// NotifyTeardown tells app at baseURL that the pairing its token holds is
// gone.
func NotifyTeardown(app, baseURL, token string) error {
	base := strings.TrimRight(baseURL, "/")
	if base == "" || token == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TeardownTimeout)
	defer cancel()
	err := pairing.Client{Base: base, HTTP: Client}.Remove(ctx, token)
	if se, ok := errors.AsType[*pairing.StatusError](err); ok {
		return StatusError{Peer: app, Status: se.Line}
	}
	return err
}
