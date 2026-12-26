package link

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire/pair"
)

// Ask is the offer this app makes to a peer it calls: one attempt at a
// time, shared by the page that started it and the loop at start, until
// the user of the peer answers it.
type Ask struct {
	// Peer names the peer in messages and the log, and keys the token
	// handed to it.
	Peer string
	// Request is what is offered; URL and PeerToken are filled at each
	// attempt.
	Request pair.Request
	// Base is the peer's address, "" when none is set; Self is where the
	// peer will call back.
	Base, Self func() string
	HTTP       *http.Client
	// Grant is what the token handed to the peer may do.
	Grant []string
	// Keep stores an approved pairing: the token the peer issued, and the
	// one handed to it.
	Keep func(issued string, handed apitoken.Token) error
	// Wanted says whether the loop at start offers.
	Wanted func() bool
	// OfferAgain says in the log how to offer again after a denial, in
	// the app's words.
	OfferAgain string
	// The loop's pace; zero takes the defaults.
	Retry, RetryMax, Poll, Renew time.Duration

	once sync.Once
	ask  *pairing.Ask
}

type Attempt = pairing.Attempt

// The offer a peer still waits on is renewed inside the five minutes it
// keeps one; a peer that refuses may not be set up yet.
func (a *Ask) loop() *pairing.Ask {
	a.once.Do(func() {
		a.ask = &pairing.Ask{
			Base: a.Base, Peer: a.Peer, Noun: a.Request.App, OfferAgain: a.OfferAgain,
			Request: a.Request, Self: a.Self, Secret: apitoken.NewSecret,
			Keep: func(p pairing.Peer) error {
				tok := apitoken.FromSecret(a.Peer+" (paired)", p.PeerToken, a.Grant)
				tok.Paired = a.Peer
				return a.Keep(p.Token, tok)
			},
			Wanted: a.Wanted, RetryRefused: true, HTTP: a.HTTP, Timeout: 10 * time.Second,
			Infof: logx.Infof, Warnf: logx.Warnf,
			Poll: cmp.Or(a.Poll, 3*time.Second), Retry: cmp.Or(a.Retry, 2*time.Second),
			RetryMax: cmp.Or(a.RetryMax, time.Minute), Renew: cmp.Or(a.Renew, 4*time.Minute),
		}
	})
	return a.ask
}

func (a *Ask) Set(att *Attempt) { a.loop().Set(att) }

func (a *Ask) Current() *Attempt { return a.loop().Current() }

func (a *Ask) Stop() { a.loop().Stop() }

func (a *Ask) client() pairing.Client {
	return pairing.Client{Base: a.Base(), HTTP: a.HTTP}
}

func (a *Ask) Start(ctx context.Context) error {
	if strings.TrimSpace(a.Base()) == "" {
		return errors.New("set the " + a.Peer + " API URL first")
	}
	_, err := a.loop().Start(ctx)
	if se, ok := errors.AsType[*pairing.StatusError](err); ok {
		if se.Msg != "" {
			err = errors.New(se.Msg)
		} else {
			err = fmt.Errorf("%s pairing request failed: %s", a.Peer, se.Line)
		}
	} else if errors.Is(err, pairing.ErrNoRequestID) {
		err = fmt.Errorf("%s answered the pairing request with no request id", a.Peer)
	}
	if err != nil {
		return fmt.Errorf("could not reach %s: %w", a.Peer, err)
	}
	return nil
}

// Notify tells the peer its token is revoked; token is the one it issued,
// taken before the stored copy is cleared.
func (a *Ask) Notify(token string) error {
	if token == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TeardownTimeout)
	defer cancel()
	err := a.client().Remove(ctx, token)
	if se, ok := errors.AsType[*pairing.StatusError](err); ok {
		return fmt.Errorf("%s pairing remove failed: %s", a.Peer, se.Line)
	}
	return err
}

// Claim polls att once; msg is the line to show for an end the user did
// not cause.
func (a *Ask) Claim(ctx context.Context, att *Attempt) (msg string, out pairing.Outcome) {
	out, err := a.loop().Claim(ctx, att)
	switch {
	case err != nil:
		return "Could not save: " + err.Error(), out
	case out == pairing.Denied:
		return "Request denied in " + a.Peer + ".", out
	case out == pairing.Gone:
		return a.Peer + " no longer has this request - connect again.", out
	}
	return "", out
}

// Run makes the offer a click would while Wanted, and waits on it until it
// is claimed, denied or cancelled.
func (a *Ask) Run(ctx context.Context) { a.loop().Run(ctx) }
