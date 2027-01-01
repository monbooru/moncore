package pairing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

type memKeeper struct {
	mu       sync.Mutex
	pairings []Peer
	checkErr error
	putErr   error
}

func (k *memKeeper) Pairings() []Peer {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.pairings)
}

func (k *memKeeper) Check() error { return k.checkErr }

func (k *memKeeper) Put(p Peer) error {
	if k.putErr != nil {
		return k.putErr
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.pairings = slices.DeleteFunc(k.pairings, func(q Peer) bool { return q.URL == p.URL })
	k.pairings = append(k.pairings, p)
	return nil
}

func (k *memKeeper) Remove(url string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.pairings = slices.DeleteFunc(k.pairings, func(p Peer) bool { return p.URL == url })
	return nil
}

type fakePeer struct {
	mu       sync.Mutex
	offers   []pair.Request
	refusals []int
	answers  []string
	polls    int
	checks   []int
	checked  []pair.Request
	auths    []string
}

func (f *fakePeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case pair.PathRequest:
		var body pair.Request
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.offers = append(f.offers, body)
		if n := len(f.offers); n <= len(f.refusals) {
			w.WriteHeader(f.refusals[n-1])
			_ = json.NewEncoder(w).Encode(monwire.Error{Error: "the name is taken", Code: monwire.CodeInvalidRequest})
			return
		}
		_ = json.NewEncoder(w).Encode(pair.Accepted{RequestID: "r1", Status: pair.Pending})
	case pair.PathCheck:
		var body pair.Request
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.checked = append(f.checked, body)
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		if len(f.checks) > 0 {
			if c := f.checks[min(len(f.checked), len(f.checks))-1]; c != http.StatusOK {
				w.WriteHeader(c)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(pair.Status{Status: pair.Approved})
	case pair.PathStatus:
		a := f.answers[min(f.polls, len(f.answers)-1)]
		f.polls++
		switch a {
		case "gone":
			w.WriteHeader(http.StatusNotFound)
		case "error":
			w.WriteHeader(http.StatusInternalServerError)
		case "approved":
			_ = json.NewEncoder(w).Encode(pair.Status{Status: pair.Approved, Token: "peer-token"})
		default:
			_ = json.NewEncoder(w).Encode(pair.Status{Status: pair.State(a)})
		}
	}
}

type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func newAsk(peer string, k *memKeeper, log *logLines) *Ask {
	a := &Ask{
		Base: func() string { return peer }, Peer: "the host", Noun: "the box", NotKept: "fix the folder",
		Request: pair.Request{App: "app", Label: "box-1", URL: "http://localhost:1", RequestedScopes: []string{}, Version: "v1"},
		Infof:   log.printf, Warnf: log.printf,
		Poll: time.Millisecond, Retry: time.Millisecond,
	}
	if k != nil {
		a.Keep, a.Keeper = k.Put, k
	}
	return a
}

func runAsk(t *testing.T, f *fakePeer, k *memKeeper, edit ...func(*Ask)) (*logLines, string) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	log := &logLines{}
	a := newAsk(srv.URL, k, log)
	for _, e := range edit {
		e(a)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a.Run(ctx)
	if ctx.Err() != nil {
		t.Error("the loop ran until its context ended")
	}
	return log, srv.URL
}

func TestAskKeepsBothTokensOfTheRequestOffered(t *testing.T) {
	f := &fakePeer{answers: []string{"pending", "pending", "approved"}}
	k := &memKeeper{}
	log, base := runAsk(t, f, k)
	p := k.Pairings()
	if len(f.offers) != 1 || len(p) != 1 || p[0].URL != base || p[0].Token != "peer-token" || p[0].PeerToken != f.offers[0].PeerToken || p[0].PeerToken == "" {
		t.Fatalf("offers = %+v, pairings = %+v", f.offers, p)
	}
	if o := f.offers[0]; o.App != "app" || o.Label != "box-1" || o.URL != "http://localhost:1" || o.Version != "v1" || o.RequestedScopes == nil {
		t.Errorf("offer = %+v", o)
	}
	want := []string{"pairing: offering the box to " + base + " as box-1", "pairing: paired with " + base}
	if !slices.Equal(log.lines, want) {
		t.Errorf("log = %q, want %q", log.lines, want)
	}
}

func TestAskOffersAgainAtOnceWhenThePeerDroppedTheRequest(t *testing.T) {
	for _, gone := range []string{"gone", "not_found"} {
		f := &fakePeer{answers: []string{"pending", gone, "pending", "denied"}}
		k := &memKeeper{}
		log, base := runAsk(t, f, k, func(a *Ask) { a.Retry = time.Hour })
		if len(f.offers) != 2 || f.offers[0].PeerToken == f.offers[1].PeerToken {
			t.Errorf("%s: offers = %+v, want two, each its own token", gone, f.offers)
		}
		if len(k.Pairings()) != 0 {
			t.Errorf("%s: a denial was kept: %+v", gone, k.Pairings())
		}
		for _, want := range []string{"pairing: " + base + " dropped the request", "pairing: " + base + " denied the pairing; restart the box to offer again"} {
			if !slices.Contains(log.lines, want) {
				t.Errorf("%s: log = %q, want %q", gone, log.lines, want)
			}
		}
	}
}

func TestAskSaysHowToOfferAgainInTheAppsWords(t *testing.T) {
	f := &fakePeer{answers: []string{"denied"}}
	log, base := runAsk(t, f, &memKeeper{}, func(a *Ask) { a.OfferAgain = "click Connect to offer again" })
	if want := "pairing: " + base + " denied the pairing; click Connect to offer again"; !slices.Contains(log.lines, want) {
		t.Errorf("log = %q, want %q", log.lines, want)
	}
}

func TestAskStopsOnARefusalUnlessToldToRetryIt(t *testing.T) {
	f := &fakePeer{refusals: []int{http.StatusBadRequest}, answers: []string{"approved"}}
	k := &memKeeper{}
	log, base := runAsk(t, f, k)
	if len(f.offers) != 1 || len(k.Pairings()) != 0 {
		t.Errorf("offers = %d, pairings = %+v", len(f.offers), k.Pairings())
	}
	if want := "pairing: " + base + " refused the offer: the name is taken; restart the box to offer again"; !slices.Contains(log.lines, want) {
		t.Errorf("log = %q, want %q", log.lines, want)
	}

	f = &fakePeer{refusals: []int{http.StatusConflict}, answers: []string{"approved"}}
	k = &memKeeper{}
	log, base = runAsk(t, f, k, func(a *Ask) { a.RetryRefused = true })
	if len(f.offers) != 2 || len(k.Pairings()) != 1 {
		t.Errorf("retried: offers = %d, pairings = %+v", len(f.offers), k.Pairings())
	}
	if want := "pairing: " + base + " refused the offer: the name is taken; trying again in 1ms"; !slices.Contains(log.lines, want) {
		t.Errorf("log = %q, want %q", log.lines, want)
	}
}

func TestAskMakesAgainAnOfferThePeerCannotTakeNow(t *testing.T) {
	f := &fakePeer{refusals: []int{http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusNotFound}, answers: []string{"approved"}}
	k := &memKeeper{}
	log, _ := runAsk(t, f, k)
	if len(f.offers) != 4 || len(k.Pairings()) != 1 {
		t.Errorf("offers = %d, pairings = %+v", len(f.offers), k.Pairings())
	}
	if want := "pairing: the host answered the offer with 503; trying again in 1ms"; log.lines[0] != want {
		t.Errorf("log = %q, want %q first", log.lines, want)
	}
}

func TestAskKeepsPollingThroughAPollThatFails(t *testing.T) {
	f := &fakePeer{answers: []string{"error", "pending", "error", "approved"}}
	k := &memKeeper{}
	runAsk(t, f, k)
	if len(f.offers) != 1 || len(k.Pairings()) != 1 {
		t.Errorf("offers = %d, pairings = %+v", len(f.offers), k.Pairings())
	}
}

func TestAskRenewsAnOfferBeforeThePeerDropsIt(t *testing.T) {
	f := &fakePeer{answers: []string{"pending"}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	a := newAsk(srv.URL, &memKeeper{}, &logLines{})
	a.Renew = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		f.mu.Lock()
		n := len(f.offers)
		f.mu.Unlock()
		if n >= 3 {
			break
		}
	}
	cancel()
	<-done
	if len(f.offers) < 3 {
		t.Errorf("offers = %d, want the offer renewed", len(f.offers))
	}
}

func TestAskOffersAgainOnlyWhenThePeerForgotIt(t *testing.T) {
	for _, tc := range []struct {
		checks []int
		token  string
		offers int
	}{
		{nil, "t", 0},
		{[]int{http.StatusNotFound}, "t", 0},
		{[]int{http.StatusForbidden}, "t", 0},
		{[]int{http.StatusServiceUnavailable, http.StatusOK}, "t", 0},
		{[]int{http.StatusUnauthorized}, "peer-token", 1},
	} {
		f := &fakePeer{checks: tc.checks, answers: []string{"approved"}}
		srv := httptest.NewServer(f)
		k := &memKeeper{pairings: []Peer{{URL: srv.URL + "/", Token: "t", PeerToken: "p"}}}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		newAsk(srv.URL, k, &logLines{}).Run(ctx)
		cancel()
		srv.Close()
		if p := k.Pairings(); len(p) != 1 || p[0].Token != tc.token {
			t.Errorf("checks %v: pairings = %+v, want the peer's token %s", tc.checks, p, tc.token)
		}
		if len(f.offers) != tc.offers {
			t.Errorf("checks %v: offered %d times, want %d", tc.checks, len(f.offers), tc.offers)
		}
		if len(f.checked) != max(1, len(tc.checks)) || f.auths[0] != "Bearer t" {
			t.Fatalf("checks %v: checked %d times, with %q", tc.checks, len(f.checked), f.auths)
		}
		if c := f.checked[0]; c.App != "app" || c.Label != "box-1" || c.URL != "http://localhost:1" || c.Version != "v1" || c.RequestedScopes == nil || c.PeerToken != "" {
			t.Errorf("checks %v: body = %+v", tc.checks, c)
		}
	}
}

func TestAskRetriesAPeerThatIsDown(t *testing.T) {
	for _, paired := range []bool{false, true} {
		f := &fakePeer{answers: []string{"approved"}}
		ln := httptest.NewUnstartedServer(f)
		addr := ln.Listener.Addr().String()
		k := &memKeeper{}
		if paired {
			k.pairings = []Peer{{URL: "http://" + addr, Token: "t", PeerToken: "p"}}
		}
		_ = ln.Listener.Close()
		done := make(chan struct{})
		a := newAsk("http://"+addr, k, &logLines{})
		a.Retry = 10 * time.Millisecond
		go func() {
			a.Run(context.Background())
			close(done)
		}()
		time.Sleep(50 * time.Millisecond)
		srv := httptest.NewUnstartedServer(f)
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Skipf("port taken meanwhile: %v", err)
		}
		srv.Listener = l
		srv.Start()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("paired %v: the peer was never reached", paired)
		}
		srv.Close()
		if p := k.Pairings(); len(p) != 1 || (paired && (p[0].Token != "t" || len(f.offers) != 0 || len(f.checked) != 1)) {
			t.Errorf("paired %v: pairings = %+v, %d offers, %d checks", paired, p, len(f.offers), len(f.checked))
		}
	}
}

func TestAskMakesNoOfferWhenNoPairingCanBeKept(t *testing.T) {
	f := &fakePeer{answers: []string{"approved"}}
	log, _ := runAsk(t, f, &memKeeper{checkErr: errors.New("read-only")})
	if len(f.offers) != 0 || len(log.lines) != 1 || !strings.HasSuffix(log.lines[0], "read-only; fix the folder") {
		t.Errorf("%d offers, log = %q", len(f.offers), log.lines)
	}
}

func TestAskStopsOnAnApprovalThatCannotBeKept(t *testing.T) {
	f := &fakePeer{answers: []string{"approved"}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	log := &logLines{}
	a := newAsk(srv.URL, &memKeeper{putErr: errors.New("read-only")}, log)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a.Run(ctx)
	if len(f.offers) != 1 || a.Current() == nil || ctx.Err() != nil {
		t.Errorf("offers = %d, attempt = %v; want one offer, left for a page to poll", len(f.offers), a.Current())
	}
	if want := "pairing: the approved pairing could not be kept: read-only; remove the box in the host, then restart it"; !slices.Contains(log.lines, want) {
		t.Errorf("log = %q, want %q", log.lines, want)
	}
}

func TestAskTakesNoAnswerWithoutARequestID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	a := newAsk(srv.URL, &memKeeper{}, &logLines{})
	if att, err := a.Start(t.Context()); !errors.Is(err, ErrNoRequestID) || att != nil || a.Current() != nil {
		t.Errorf("Start = %v, %v", att, err)
	}
}

func TestTwoClaimsOfOneApprovalKeepItOnce(t *testing.T) {
	f := &fakePeer{answers: []string{"approved"}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	var kept atomic.Int32
	a := newAsk(srv.URL, nil, &logLines{})
	a.Keep = func(Peer) error { kept.Add(1); return nil }
	att, err := a.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first, _ := a.Claim(t.Context(), att)
	second, _ := a.Claim(t.Context(), att)
	if first != Committed || second != Waiting || kept.Load() != 1 || a.Current() != nil {
		t.Errorf("claims = %v, %v, kept %d times", first, second, kept.Load())
	}
}

func TestAStopEndsTheLoop(t *testing.T) {
	f := &fakePeer{answers: []string{"pending"}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	a := newAsk(srv.URL, nil, &logLines{})
	a.Keep = func(Peer) error { return nil }
	done := make(chan struct{})
	go func() { a.Run(t.Context()); close(done) }()
	for a.Current() == nil {
		time.Sleep(time.Millisecond)
	}
	a.Stop()
	a.Set(nil)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop outlived a stop")
	}
}

func TestAPauseEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if pause(ctx, time.Hour) {
		t.Error("a pause outlived its context")
	}
	if !pause(t.Context(), time.Millisecond) {
		t.Error("a pause did not end on its own")
	}
}

func TestCallsToThePeerTakeNoProxyFromTheEnvironment(t *testing.T) {
	tr, ok := defaultClient.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil || defaultClient.CheckRedirect == nil {
		t.Error("the peer client takes a proxy or follows a redirect")
	}
}

func TestOnlyA200AnswersARequestButAnySuccessARemove(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	c := Client{Base: srv.URL}
	if _, err := c.Request(t.Context(), pair.Request{App: "a"}); err == nil {
		t.Error("a 201 answered a request")
	}
	if err := c.Remove(t.Context(), "t"); err != nil {
		t.Errorf("a 201 refused a remove: %v", err)
	}
}

func TestAPollThatMeetsAnotherWaitsForItsToken(t *testing.T) {
	var polls atomic.Int32
	asked, answer := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if polls.Add(1) > 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		close(asked)
		<-answer
		_, _ = w.Write([]byte(`{"status":"approved","token":"minted"}`))
	}))
	defer srv.Close()
	var kept atomic.Int32
	a := newAsk(srv.URL, nil, &logLines{})
	a.Keep = func(Peer) error { kept.Add(1); return nil }
	att := &Attempt{ID: "1"}
	a.Set(att)
	first, second := make(chan Outcome, 1), make(chan Outcome, 1)
	go func() { o, _ := a.Claim(t.Context(), att); first <- o }()
	<-asked
	go func() { o, _ := a.Claim(t.Context(), att); second <- o }()

	time.Sleep(100 * time.Millisecond)
	close(answer)
	if a, b := <-first, <-second; a != Committed || b != Waiting || kept.Load() != 1 {
		t.Errorf("claims = %v, %v, kept %d times", a, b, kept.Load())
	}
}
