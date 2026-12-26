package link

import (
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

type answerHost struct {
	paired  map[string]bool
	minted  []string
	moved   []string
	refuses string
	target  string
	minting func(Offer)
}

func newAnswer(h *answerHost) *Answer {
	return &Answer{
		Pairs:      NewStore(),
		Window:     &Window{},
		Companions: []string{"companion", "worker"},
		Local:      func(*http.Request) bool { return false },
		Target:     func(Offer) string { return h.target },
		CORS:       func(http.ResponseWriter, *http.Request) bool { return true },
		Admit: func(r *http.Request, b Body) (Offer, *pairing.Refusal) {
			if b.App == h.refuses {
				return Offer{}, &pairing.Refusal{Status: http.StatusConflict, Code: pair.CodeAlreadyPaired, Msg: "taken"}
			}
			o := Offer{Request: pairing.Request{App: b.App, Label: b.Label, Source: "127.0.0.1", URL: b.URL}, Labeled: b.App == "worker"}
			return o, nil
		},
		Pairings: h,
		Moved:    func(secret, advertised, source string) { h.moved = append(h.moved, secret+" "+advertised+" "+source) },
	}
}

func (h *answerHost) Paired(key string) bool { return h.paired[key] }

func (h *answerHost) Mint(o Offer) (string, error) {
	if h.minting != nil {
		h.minting(o)
	}
	h.minted = append(h.minted, o.Paired())
	return "secret-for-" + o.Paired(), nil
}

func (h *answerHost) Unpair(r *http.Request) (string, error) {
	if r.Header.Get("Authorization") != "Bearer held" {
		return "", nil
	}
	return "companion", nil
}

func (h *answerHost) Holder(secret string) string {
	if secret == "held" {
		return "companion"
	}
	return ""
}

func call(h http.HandlerFunc, method, target, auth, body string) (int, map[string]string, http.Header) {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:5000"
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h(w, r)
	out := map[string]string{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Header()
}

func TestAnOfferWaitsForAClickAndItsTokenGoesOutOnce(t *testing.T) {
	host := &answerHost{}
	a := newAnswer(host)
	code, got, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"plugin","requested_scopes":[]}`)
	if code != http.StatusOK || got["status"] != string(pair.Pending) {
		t.Fatalf("offer: %d %v", code, got)
	}
	id := got["request_id"]
	if _, st, _ := call(a.Status, "GET", pair.PathStatus+"?id="+id, "", ""); st["status"] != string(pair.Pending) || st["token"] != "" {
		t.Fatalf("pending poll: %v", st)
	}
	a.Pairs.SetState(id, pair.Approved)
	_, st, hdr := call(a.Status, "GET", pair.PathStatus+"?id="+id, "", "")
	if st["token"] != "secret-for-plugin" || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("approved poll: %v %v", st, hdr)
	}
	if code, _, _ := call(a.Status, "GET", pair.PathStatus+"?id="+id, "", ""); code != http.StatusNotFound || len(host.minted) != 1 {
		t.Errorf("second poll: %d, minted %v", code, host.minted)
	}
}

func TestAnOfferTheAppRefusesGetsItsReason(t *testing.T) {
	a := newAnswer(&answerHost{refuses: "plugin"})
	code, got, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"plugin"}`)
	if code != http.StatusConflict || got["code"] != pair.CodeAlreadyPaired || got["error"] != "taken" {
		t.Errorf("refused offer: %d %v", code, got)
	}
	if code, got, _ := call(a.Request, "POST", pair.PathRequest, "", `{}`); code != http.StatusBadRequest || got["code"] != monwire.CodeInvalidRequest {
		t.Errorf("offer without an app: %d %v", code, got)
	}
}

func TestTheWindowApprovesACompanionThatAnswers(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer peer.Close()
	host := &answerHost{target: peer.URL}
	a := newAnswer(host)
	a.Window.Open(WindowLength)
	_, got, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"worker","label":"gpu"}`)
	_, st, _ := call(a.Status, "GET", pair.PathStatus+"?id="+got["request_id"], "", "")
	if st["token"] == "" {
		t.Fatalf("a companion's offer in the window waits: %v", st)
	}
	_, plugin, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"plugin"}`)
	if _, st, _ := call(a.Status, "GET", pair.PathStatus+"?id="+plugin["request_id"], "", ""); st["status"] != string(pair.Pending) {
		t.Errorf("a plugin was approved without a click: %v", st)
	}
	o, _ := a.Pairs.Get(plugin["request_id"])
	o.Auto = true
	o.Request = pairing.Request{App: "worker", Label: "gpu", Source: "127.0.0.1"}
	o.Labeled = true
	a.Minted(o)
	if made := a.Window.List(); len(made) != 1 || made[0].App != "worker:gpu" || made[0].Label != "gpu" {
		t.Errorf("the window's trace = %+v", made)
	}
	if n := a.Window.AutoNotice("/settings", "/settings#labeled"); n.Href != "/settings#labeled" || n.Text() != "gpu paired automatically" {
		t.Errorf("notice = %+v %q", n, n.Text())
	}
}

func TestTheWindowLeavesAnOfferToAClickWhenThePeerIsDown(t *testing.T) {
	a := newAnswer(&answerHost{target: "http://127.0.0.1:1"})
	a.Window.Open(WindowLength)
	_, got, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"companion"}`)
	if _, st, _ := call(a.Status, "GET", pair.PathStatus+"?id="+got["request_id"], "", ""); st["status"] != string(pair.Pending) {
		t.Errorf("an unreachable companion was approved: %v", st)
	}
}

func TestRemoveAndCheckGoByThePeersToken(t *testing.T) {
	host := &answerHost{}
	a := newAnswer(host)
	if code, got, _ := call(a.Remove, "POST", pair.PathRemove, "Bearer other", ""); code != http.StatusUnauthorized || got["code"] != monwire.CodeUnauthorized {
		t.Errorf("remove with no pairing: %d %v", code, got)
	}
	if code, got, _ := call(a.Remove, "POST", pair.PathRemove, "Bearer held", ""); code != http.StatusOK || got["status"] != string(pair.Removed) {
		t.Errorf("remove: %d %v", code, got)
	}
	if code, _, _ := call(a.Check, "POST", pair.PathCheck, "Bearer other", `{}`); code != http.StatusUnauthorized {
		t.Errorf("check with no pairing: %d", code)
	}
	if code, got, _ := call(a.Check, "POST", pair.PathCheck, "Bearer held", `{"url":"http://localhost:9000"}`); code != http.StatusOK || got["status"] != string(pair.Approved) {
		t.Errorf("check: %d %v", code, got)
	}
	call(a.Check, "POST", pair.PathCheck, "Bearer held", `{"url":"not a url"}`)
	call(a.Note(func(http.ResponseWriter, *http.Request) {}), "GET", "/api/v1/x", "Bearer held", "")
	want := []string{"held http://localhost:9000 127.0.0.1", "held  127.0.0.1", "held  127.0.0.1"}
	if strings.Join(host.moved, "|") != strings.Join(want, "|") {
		t.Errorf("moved = %q, want %q", host.moved, want)
	}
}

func TestAnOfferReadForItsWordsAloneTakesAnyPluginPart(t *testing.T) {
	a := newAnswer(&answerHost{})
	odd := `{"app":"plugin","buttons":"not a list"}`
	if code, got, _ := call(a.Request, "POST", pair.PathRequest, "", odd); code != http.StatusOK || got["status"] != string(pair.Pending) {
		t.Errorf("read for its words alone: %d %v", code, got)
	}
}

func TestAnOffersOwnPartIsReadIntoItsExtra(t *testing.T) {
	host := &answerHost{}
	a := newAnswer(host)
	type part struct {
		Size int `json:"size"`
	}
	a.Extra = func() any { return &part{} }
	var got Body
	a.Admit = func(r *http.Request, b Body) (Offer, *pairing.Refusal) {
		got = b
		return Offer{Request: pairing.Request{App: b.App}}, nil
	}
	if code, _, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"peer","size":"big"}`); code != http.StatusBadRequest {
		t.Errorf("a part of the wrong shape: %d, want 400", code)
	}
	if code, _, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"peer","size":3}`); code != http.StatusOK {
		t.Errorf("an offer with its part: %d", code)
	}
	if p, ok := got.Extra.(*part); got.App != "peer" || !ok || p.Size != 3 {
		t.Errorf("admitted %+v, extra %#v", got.Request, got.Extra)
	}
}

func TestPendingListsTheOffersAClickWaitsOn(t *testing.T) {
	a := newAnswer(&answerHost{})
	for _, app := range []string{"one", "two"} {
		if code, _, _ := call(a.Request, "POST", pair.PathRequest, "", `{"app":"`+app+`"}`); code != http.StatusOK {
			t.Fatalf("offer from %s: %d", app, code)
		}
	}
	if rows := a.Pending(nil); len(rows) != 2 || rows[0].App != "one" || rows[0].Source != "127.0.0.1" || rows[0].ID == "" || rows[0].Cell != "" {
		t.Errorf("rows = %+v", rows)
	}
	rows := a.Pending(func(o Offer) (template.HTML, bool) { return template.HTML("<em>" + o.App + "</em>"), o.App != "one" })
	if len(rows) != 1 || rows[0].App != "two" || rows[0].Cell != "<em>two</em>" {
		t.Errorf("rows with a cell = %+v", rows)
	}
}
