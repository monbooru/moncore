package pairing

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

// The client of a call with no HTTP of its own takes no proxy from the
// environment, which would be handed a peer's token, and follows no
// redirect, which could carry it to any host.
var defaultClient = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return &http.Client{Transport: t, Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}()

type StatusError struct {
	Status    int
	Msg, Line string
}

func (e *StatusError) Error() string { return cmp.Or(e.Msg, e.Line) }

type Client struct {
	Base string
	HTTP *http.Client
}

func (c Client) Request(ctx context.Context, body pair.Request) (pair.Accepted, error) {
	var out pair.Accepted
	return out, c.call(ctx, http.MethodPost, pair.PathRequest, "", body, &out, false)
}

func (c Client) Status(ctx context.Context, id string) (pair.Status, error) {
	var out pair.Status
	return out, c.call(ctx, http.MethodGet, pair.PathStatus+"?id="+url.QueryEscape(id), "", nil, &out, false)
}

func (c Client) Check(ctx context.Context, token string, body pair.Request) error {
	return c.call(ctx, http.MethodPost, pair.PathCheck, token, body, nil, false)
}

func (c Client) Remove(ctx context.Context, token string) error {
	return c.call(ctx, http.MethodPost, pair.PathRemove, token, nil, nil, true)
}

const maxAnswer = 1 << 16

// call takes a 200 as the answer, any 2xx when anySuccess; out is decoded
// when it can be and left as it is when not, as a peer's odd body is.
func (c Client) call(ctx context.Context, method, path, token string, body, out any, anySuccess bool) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Base, "/")+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := cmp.Or(c.HTTP, defaultClient).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK || anySuccess && resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		if out != nil {
			_ = json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(out)
		}
		return nil
	}
	var e monwire.Error
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&e)
	return &StatusError{Status: resp.StatusCode, Msg: e.Error, Line: resp.Status}
}
