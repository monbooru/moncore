package link

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire/pair"
)

func askOf(base string) *Ask {
	return &Ask{Peer: "gallery-app", Base: func() string { return base }, Self: func() string { return "http://self:1" },
		Request: pair.Request{App: "fetcher", RequestedScopes: []string{"read", "write"}, Version: "1.2.3"}}
}

func TestPairRequestAndStatus(t *testing.T) {
	var gotApp, gotPeer, gotVersion string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == pair.PathRequest:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotApp, _ = body["app"].(string)
			gotPeer, _ = body["peer_token"].(string)
			gotVersion, _ = body["version"].(string)
			_, _ = w.Write([]byte(`{"request_id":"abc","status":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == pair.PathStatus:
			_, _ = w.Write([]byte(`{"status":"approved","token":"peer-secret"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer peer.Close()
	a := askOf(peer.URL)
	a.Request.Version = "1.2.3"
	var issued, handed string
	a.Keep = func(i string, h apitoken.Token) error { issued, handed = i, h.TokenHash; return nil }

	if err := a.Start(context.Background()); err != nil || a.Current() == nil || a.Current().ID != "abc" {
		t.Fatalf("start: attempt=%v err=%v", a.Current(), err)
	}
	secret := a.Current().Secret
	if gotApp != "fetcher" || gotPeer != secret || len(secret) != 32 || gotVersion != "1.2.3" {
		t.Errorf("request body: app=%q peer=%q version=%q", gotApp, gotPeer, gotVersion)
	}
	if msg, out := a.Claim(context.Background(), a.Current()); msg != "" || out != pairing.Committed {
		t.Fatalf("claim: msg=%q out=%v", msg, out)
	}
	if issued != "peer-secret" || handed != apitoken.Hash(secret) {
		t.Errorf("kept issued=%q handed=%q", issued, handed)
	}
}

func TestPairRequestRefusesAnAnswerWithNoID(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == pair.PathRequest {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		_, _ = w.Write([]byte("<!DOCTYPE html><title>setup</title>"))
	}))
	defer peer.Close()

	a := askOf(peer.URL)
	err := a.Start(context.Background())
	if err == nil || a.Current() != nil {
		t.Fatalf("start: attempt=%v err=%v; the poll would wait on a request the peer never filed", a.Current(), err)
	}
}

func TestPairTeardown(t *testing.T) {
	var gotPath, gotAuth string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if gotAuth != "Bearer issued" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer peer.Close()

	a := askOf(peer.URL)
	if err := a.Notify("issued"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if gotPath != pair.PathRemove || gotAuth != "Bearer issued" {
		t.Errorf("path = %q auth = %q", gotPath, gotAuth)
	}
	if err := a.Notify("wrong"); err == nil {
		t.Error("a refused teardown should be reported")
	}
	if err := askOf("http://127.0.0.1:1").Notify("t"); err == nil {
		t.Error("an unreachable peer should be reported")
	}
}

func TestAnApprovalIsKeptOnceAndEndsTheLoop(t *testing.T) {
	var polls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pair.PathRequest:
			_, _ = w.Write([]byte(`{"request_id":"r","status":"pending"}`))
		case pair.PathStatus:
			if polls.Add(1) < 2 {
				_, _ = w.Write([]byte(`{"status":"pending"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"approved","token":"issued"}`))
		}
	}))
	defer peer.Close()
	a := askOf(peer.URL)
	a.Grant = []string{"read"}
	a.Poll = time.Millisecond
	a.Wanted = func() bool { return true }
	var kept []string
	a.Keep = func(issued string, handed apitoken.Token) error {
		kept = append(kept, issued+" "+handed.Paired+" "+handed.Name)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.Run(ctx)
	if len(kept) != 1 || kept[0] != "issued gallery-app gallery-app (paired)" || a.Current() != nil {
		t.Errorf("kept %q, attempt %v; want one pairing and no attempt left", kept, a.Current())
	}
	if ctx.Err() != nil {
		t.Error("the loop ran until its context ended")
	}
}
