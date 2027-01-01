package pairing

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monbooru/monwire/pair"
)

// Peer is a pairing a Keeper holds: the peer's address, the token it
// issued, and the one handed to it.
type Peer struct {
	URL, Token, PeerToken string
}

// Keeper holds the pairings made before. Check says whether one more could
// be kept, writing nothing new.
type Keeper interface {
	Pairings() []Peer
	Check() error
	Remove(url string) error
}

// Ask offers this program to a peer until someone there answers: one offer
// at a time, which a page may make and poll as well as Run.
type Ask struct {
	// Base is the peer's address, read at each call.
	Base func() string
	// Peer names the peer in errors and advice.
	Peer string
	// Noun names this program in the log ("the worker").
	Noun string
	// NotKept is the advice logged when no pairing can be kept.
	NotKept string
	// OfferAgain, after a denial or a refusal, says how to offer again,
	// "restart" Noun "to offer again" when empty.
	OfferAgain string
	// Request is what is offered: PeerToken is drawn at each offer, and URL
	// comes from Self when it is set.
	Request pair.Request
	Self    func() string
	// Secret draws the token handed to the peer; rand.Text when nil.
	Secret func() string
	// Keep stores an approved pairing. Keeper, when set, holds the pairings
	// made before, which Run checks first.
	Keep   func(Peer) error
	Keeper Keeper
	// Wanted says whether Run offers; always when nil.
	Wanted func() bool
	// RetryRefused retries a refusal as it does a peer that is down, for a
	// peer that may not be set up yet; otherwise a refusal ends Run.
	RetryRefused bool
	HTTP         *http.Client
	// Timeout bounds each call; zero leaves it to HTTP.
	Timeout      time.Duration
	Infof, Warnf func(format string, args ...any)
	// Poll paces the polls; Retry, doubling up to RetryMax, the offers a
	// peer did not take; Renew, when set, renews an offer before the peer
	// drops it.
	Poll, Retry, RetryMax, Renew time.Duration

	// claiming has one poll in flight: the peer gives the token to one alone
	// and answers the next that it has no request.
	claiming sync.Mutex
	mu       sync.Mutex
	attempt  *Attempt
	done     atomic.Bool
}

// Attempt is one offer waiting on the peer, with the token handed to it.
type Attempt struct {
	ID, Secret string
}

// Outcome is what a poll of an attempt found.
type Outcome int

const (
	Waiting Outcome = iota
	Committed
	Denied
	Gone
)

// ErrNoRequestID is a 200 that did not come from a pairing route.
var ErrNoRequestID = errors.New("no request id in the answer")

// Refused says whether err is the peer turning the offer down, rather than
// a peer that is down, has no pairing route yet, or asks to wait.
func Refused(err error) bool {
	se, ok := errors.AsType[*StatusError](err)
	return ok && se.Status >= 400 && se.Status < 500 && se.Status != http.StatusNotFound && se.Status != http.StatusTooManyRequests
}

func (a *Ask) Set(att *Attempt) {
	a.mu.Lock()
	a.attempt = att
	a.mu.Unlock()
}

func (a *Ask) Current() *Attempt {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.attempt
}

// take is a compare-and-clear, so two concurrent polls cannot both commit
// one approval.
func (a *Ask) take(att *Attempt) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.attempt != att {
		return false
	}
	a.attempt = nil
	return true
}

// Stop ends Run: the user took the pairing in hand.
func (a *Ask) Stop() { a.done.Store(true) }

func (a *Ask) base() string { return strings.TrimRight(a.Base(), "/") }

func (a *Ask) client() Client { return Client{Base: a.base(), HTTP: a.HTTP} }

func (a *Ask) call(ctx context.Context) (context.Context, context.CancelFunc) {
	if a.Timeout > 0 {
		return context.WithTimeout(ctx, a.Timeout)
	}
	return context.WithCancel(ctx)
}

func (a *Ask) infof(format string, args ...any) { logOr(a.Infof)(format, args...) }

func (a *Ask) warnf(format string, args ...any) { logOr(a.Warnf)(format, args...) }

func (a *Ask) offerAgain() string {
	return cmp.Or(a.OfferAgain, "restart "+a.Noun+" to offer again")
}

func logOr(f func(string, ...any)) func(string, ...any) {
	if f == nil {
		return log.Printf
	}
	return f
}

// Start makes a new offer, replacing the attempt before it. A refusal is a
// *StatusError.
func (a *Ask) Start(ctx context.Context) (*Attempt, error) {
	req := a.Request
	if a.Self != nil {
		req.URL = a.Self()
	}
	req.PeerToken = rand.Text()
	if a.Secret != nil {
		req.PeerToken = a.Secret()
	}
	ctx, cancel := a.call(ctx)
	defer cancel()
	accepted, err := a.client().Request(ctx, req)
	if err != nil {
		return nil, err
	}
	if accepted.RequestID == "" {
		return nil, ErrNoRequestID
	}
	att := &Attempt{ID: accepted.RequestID, Secret: req.PeerToken}
	a.Set(att)
	as := ""
	if req.Label != "" {
		as = " as " + req.Label
	}
	a.infof("pairing: offering %s to %s%s", a.Noun, a.base(), as)
	return att, nil
}

const notFound pair.State = "not_found"

// A peer that dropped the request answers 404, or 200 with the state
// not_found. A poll that fails is Waiting: the peer may be down, or keep the
// request for the next poll. The error is Keep's, att then left in place.
func (a *Ask) Claim(ctx context.Context, att *Attempt) (Outcome, error) {
	a.claiming.Lock()
	defer a.claiming.Unlock()
	if a.Current() != att {
		return Waiting, nil
	}
	ctx, cancel := a.call(ctx)
	defer cancel()
	st, err := a.client().Status(ctx, att.ID)
	if se, ok := errors.AsType[*StatusError](err); ok && se.Status == http.StatusNotFound || err == nil && st.Status == notFound {
		a.take(att)
		a.infof("pairing: %s dropped the request", a.base())
		return Gone, nil
	}
	switch {
	case err != nil:
	case st.Status == pair.Denied || st.Status == pair.Removed:
		a.take(att)
		a.done.Store(true)
		a.warnf("pairing: %s denied the pairing; %s", a.base(), a.offerAgain())
		return Denied, nil
	case st.Status == pair.Approved && st.Token != "":
		if !a.take(att) {
			return Waiting, nil
		}
		if err := a.Keep(Peer{URL: a.base(), Token: st.Token, PeerToken: att.Secret}); err != nil {
			a.Set(att)
			return Waiting, err
		}
		a.done.Store(true)
		a.infof("pairing: paired with %s", a.base())
		return Committed, nil
	}
	return Waiting, nil
}

// Run offers while Wanted until the offer is claimed, denied, refused or
// cancelled, retrying while the peer is down. Already paired in Keeper, it
// offers again only once the peer answers a check with 401.
func (a *Ask) Run(ctx context.Context) {
	if a.Keeper != nil && !a.unknown(ctx) {
		return
	}
	retry, retryMax := cmp.Or(a.Retry, 5*time.Second), cmp.Or(a.RetryMax, time.Minute)
	wait := retry
	for (a.Wanted == nil || a.Wanted()) && !a.done.Load() {
		att, err := a.Start(ctx)
		if err == nil {
			wait = retry
			if !a.waitOn(ctx, att) {
				return
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if Refused(err) {
			if !a.RetryRefused {
				a.warnf("pairing: %s refused the offer: %v; %s", a.base(), err, a.offerAgain())
				return
			}
			err = fmt.Errorf("%s refused the offer: %w", a.base(), err)
		} else if se, ok := errors.AsType[*StatusError](err); ok {
			err = fmt.Errorf("%s answered the offer with %d", a.Peer, se.Status)
		} else if errors.Is(err, ErrNoRequestID) {
			err = fmt.Errorf("%s answered the offer with no request id", a.Peer)
		}
		a.infof("pairing: %v; trying again in %s", err, wait)
		if !pause(ctx, wait) {
			return
		}
		wait = min(2*wait, retryMax)
	}
}

// unknown checks the pairings Keeper holds with the peer: true when there
// is none left and one could be kept.
func (a *Ask) unknown(ctx context.Context) bool {
	base := a.base()
	for _, p := range a.Keeper.Pairings() {
		if strings.TrimRight(p.URL, "/") != base {
			continue
		}
		if a.known(ctx, p.Token) {
			return false
		}
		a.infof("pairing: %s no longer knows %s; offering again", base, a.Noun)
		if err := a.Keeper.Remove(p.URL); err != nil {
			a.warnf("pairing: forgetting %s: %v", base, err)
			return false
		}
	}
	if err := a.Keeper.Check(); err != nil {
		a.warnf("pairing: not offering %s to %s, a pairing could not be kept: %v; %s", a.Noun, base, err, a.NotKept)
		return false
	}
	return true
}

// known asks the peer whether it still knows this program by its token,
// retrying while the peer is down. Only a 401 is a no: a peer older than
// the route answers 403, and the pairing stays.
func (a *Ask) known(ctx context.Context, token string) bool {
	req := a.Request
	req.PeerToken = ""
	c := a.client()
	retryMax := cmp.Or(a.RetryMax, time.Minute)
	for wait := cmp.Or(a.Retry, 5*time.Second); ; wait = min(2*wait, retryMax) {
		err := c.Check(ctx, token, req)
		var se *StatusError
		switch {
		case errors.As(err, &se) && se.Status == http.StatusUnauthorized:
			return false
		case err == nil || errors.As(err, &se) && se.Status < 500:
			a.infof("pairing: paired with %s", c.Base)
			return true
		case errors.As(err, &se):
			err = fmt.Errorf("%s answered the check with %d", a.Peer, se.Status)
		}
		if ctx.Err() != nil {
			return true
		}
		a.infof("pairing: %v; trying again in %s", err, wait)
		if !pause(ctx, wait) {
			return true
		}
	}
}

// waitOn polls the attempt itself, since no page may be open to poll it.
// True asks for a fresh offer.
func (a *Ask) waitOn(ctx context.Context, att *Attempt) bool {
	var renewAt time.Time
	if a.Renew > 0 {
		renewAt = time.Now().Add(a.Renew)
	}
	for {
		if !pause(ctx, cmp.Or(a.Poll, 2*time.Second)) {
			return false
		}
		if a.Current() != att {
			return !a.done.Load()
		}
		if !renewAt.IsZero() && time.Now().After(renewAt) {
			return true
		}
		out, err := a.Claim(ctx, att)
		switch {
		case err != nil:
			a.warnf("pairing: the approved pairing could not be kept: %v; remove %s in %s, then restart it", err, a.Noun, a.Peer)
			return false
		case out == Committed || out == Denied:
			return false
		case out == Gone:
			return true
		}
	}
}

func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
