package pairing

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

func TestPollHandsTheTokenToOneClaimAndRetriesAFailedMint(t *testing.T) {
	s := NewStore[Request]()
	if _, f := s.Poll("nope", nil); f == nil || f.Status != http.StatusNotFound || f.Code != monwire.CodeNotFound {
		t.Fatalf("unknown id = %+v, want 404 %s", f, monwire.CodeNotFound)
	}
	id, _ := s.Create(Request{App: "monedit"})
	mints := 0
	mint := func(Request) (string, error) {
		mints++
		if mints == 1 {
			return "", errors.New("disk full")
		}
		return "secret", nil
	}
	if body, f := s.Poll(id, mint); f != nil || body.Status != pair.Pending || mints != 0 {
		t.Fatalf("pending poll = %+v %+v after %d mints", body, f, mints)
	}
	s.SetState(id, pair.Approved)
	if _, f := s.Poll(id, mint); f == nil || f.Status != http.StatusInternalServerError || f.Code != pair.CodeMintFailed || f.Msg != "disk full" {
		t.Fatalf("failed mint = %+v", f)
	}
	body, f := s.Poll(id, mint)
	if f != nil || body.Status != pair.Approved || body.Token != "secret" {
		t.Fatalf("retried poll = %+v %+v", body, f)
	}
	if _, f := s.Poll(id, mint); f == nil || f.Status != http.StatusNotFound {
		t.Errorf("a collected request still answers %+v", f)
	}
}

func TestPollLeavesAClaimInFlightTokenless(t *testing.T) {
	s := NewStore[Request]()
	id, _ := s.Create(Request{App: "monedit"})
	s.SetState(id, pair.Approved)
	s.claim(id)
	if body, f := s.Poll(id, func(Request) (string, error) { return "x", nil }); f != nil || body.Status != pair.Approved || body.Token != "" {
		t.Errorf("poll during a claim = %+v %+v, want approved with no token", body, f)
	}
}

func TestOfferRefusesPastTheCap(t *testing.T) {
	s := NewStore[Request]()
	for i := range MaxPending {
		if a, f := s.Take(Request{App: string(rune('a' + i))}); f != nil || a.Status != pair.Pending || a.RequestID == "" {
			t.Fatalf("offer %d = %+v %+v", i, a, f)
		}
	}
	if _, f := s.Take(Request{App: "late"}); f == nil || f.Status != http.StatusTooManyRequests || f.Code != pair.CodeTooMany {
		t.Errorf("offer past the cap = %+v", f)
	}
}

func TestDecodeOfferFillsAnEmbeddingBody(t *testing.T) {
	var body struct {
		pair.Request
		Contract int `json:"contract"`
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"app":"monedit","contract":2}`))
	if f := DecodeOffer(httptest.NewRecorder(), r, &body); f != nil || body.App != "monedit" || body.Contract != 2 {
		t.Fatalf("decode = %+v %+v", f, body)
	}
	r = httptest.NewRequest("POST", "/", strings.NewReader(`{"app":"monworker","label":"gpu-box"}`))
	var labelled pair.Request
	if f := DecodeOffer(httptest.NewRecorder(), r, &labelled); f != nil || labelled.Label != "gpu-box" {
		t.Fatalf("decode = %+v %+v", f, labelled)
	}
	for _, in := range []string{`{}`, `{"app":""}`, `not json`, `{"app":"monworker","label":"gpu box"}`, `{"app":"x","pad":"` + strings.Repeat("a", maxOfferBody) + `"}`} {
		var b pair.Request
		r := httptest.NewRequest("POST", "/", strings.NewReader(in))
		if f := DecodeOffer(httptest.NewRecorder(), r, &b); f == nil || f.Status != http.StatusBadRequest || f.Code != monwire.CodeInvalidRequest {
			t.Errorf("%.20q = %+v, want 400 %s", in, f, monwire.CodeInvalidRequest)
		}
	}
}

func TestValidApp(t *testing.T) {
	for name, want := range map[string]bool{
		"monedit": true, "a_b-C9": true, strings.Repeat("a", 32): true,
		"": false, strings.Repeat("a", 33): false, "a b": false, "a/b": false, "é": false,
	} {
		if got := ValidApp(name); got != want {
			t.Errorf("ValidApp(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestDecodeOfferReadsTheFirstValueAndLeavesTheRest(t *testing.T) {
	var body pair.Request
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"app":"x","label":"y"} trailing`))
	if f := DecodeOffer(httptest.NewRecorder(), r, &body); f != nil || body.App != "x" || body.Label != "y" {
		t.Errorf("decode = %+v, %+v", f, body)
	}
}
