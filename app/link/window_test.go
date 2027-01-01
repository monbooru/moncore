package link

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire/pair"
)

func offerFrom(t *testing.T, a *Answer, remote, body string, headers ...string) string {
	t.Helper()
	r := httptest.NewRequest("POST", pair.PathRequest, strings.NewReader(body))
	r.RemoteAddr = remote
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	a.Request(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("offer %s = %d %s", body, w.Code, w.Body.String())
	}
	var got pair.Accepted
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got.RequestID
}

func TestOpeningTheWindowApprovesWhatAlreadyWaits(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer peer.Close()
	host := &answerHost{paired: map[string]bool{"worker:old": true}, target: peer.URL}
	a := newAnswer(host)
	a.Target = func(o Offer) string {
		if o.Label == "ghost" {
			return "http://127.0.0.1:1"
		}
		return peer.URL
	}
	host.minting = a.Minted
	a.Admit = func(r *http.Request, b Body) (Offer, *pairing.Refusal) {
		src, _, _ := strings.Cut(r.RemoteAddr, ":")
		return Offer{Request: pairing.Request{App: b.App, Label: b.Label, Source: src}, Labeled: b.App == "worker"}, nil
	}
	approved := []string{
		offerFrom(t, a, "127.0.0.1:5000", `{"app":"companion"}`),
		offerFrom(t, a, "192.168.1.9:5000", `{"app":"worker","label":"nas"}`),
	}
	waiting := map[string]string{
		"a plugin":           offerFrom(t, a, "127.0.0.1:5000", `{"app":"plugin"}`),
		"a forwarded worker": offerFrom(t, a, "127.0.0.1:5000", `{"app":"worker","label":"attic"}`, "X-Forwarded-For", "192.168.1.9"),
		"one a proxy names":  offerFrom(t, a, "127.0.0.1:5000", `{"app":"worker","label":"via"}`, "Via", "1.1 proxy"),
		"a public worker":    offerFrom(t, a, "203.0.113.5:5000", `{"app":"worker","label":"far"}`),
		"an unreachable one": offerFrom(t, a, "127.0.0.1:5000", `{"app":"worker","label":"ghost"}`),
		"a re-pair":          offerFrom(t, a, "127.0.0.1:5000", `{"app":"worker","label":"old"}`),
	}
	if got := a.Toggle(t.Context(), true, "127.0.0.1"); got != "Accepting pairings for 10 minutes." || a.Window.closesAt().IsZero() {
		t.Fatalf("open = %q, closes %v", got, a.Window.closesAt())
	}
	for _, id := range approved {
		if o, _ := a.Pairs.Get(id); o.State != pair.Approved {
			t.Errorf("%s: state %q, want approved when the window opened", o.Paired(), o.State)
		}
		if _, st, _ := call(a.Status, "GET", pair.PathStatus+"?id="+id, "", ""); st["token"] == "" {
			t.Errorf("%s: no token on the claim", id)
		}
	}
	for name, id := range waiting {
		if o, _ := a.Pairs.Get(id); o.State != pair.Pending {
			t.Errorf("%s: state %q, want pending on its card", name, o.State)
		}
	}
	if made := a.Window.List(); len(made) != 2 {
		t.Errorf("the trace = %+v, want the two the window approved", made)
	}
	if got := a.Toggle(t.Context(), false, "127.0.0.1"); got != "Pairings closed." || !a.Window.closesAt().IsZero() {
		t.Errorf("close = %q, closes %v", got, a.Window.closesAt())
	}
}
