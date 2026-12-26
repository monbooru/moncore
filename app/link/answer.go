package link

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire/pair"
)

// Body is an offer as a peer sends it: the words of a pairing, and in Extra
// what the app reads of it beyond them.
type Body struct {
	pair.Request
	Extra any `json:"-"`
}

// withExtra reads an offer into its words and its Extra: a part of the
// wrong shape in either refuses it.
type withExtra struct{ b *Body }

func (x withExtra) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &x.b.Request); err != nil {
		return err
	}
	return json.Unmarshal(data, x.b.Extra)
}

// Answer answers the offers of peers: it keeps them until a click, or the
// Window, approves them, and serves the pairing routes a peer calls. The
// routes sit outside the API's auth, since the user's approval is the gate.
type Answer struct {
	Pairs *Store
	// Window is nil for an app that approves every offer with a click.
	Window *Window
	// Companions are the apps the Window approves.
	Companions []string
	// Local says a request comes from an app on this computer, whose offer
	// is approved at any time.
	Local func(r *http.Request) bool
	// Target is the address the app will call a peer at, which must answer
	// first; the offer's own by default.
	Target func(Offer) string

	// CORS sets a route's headers, and says whether to go on.
	CORS func(w http.ResponseWriter, r *http.Request) bool
	// Extra makes the value an offer's own part is read into, nil for an app
	// that reads the words of a pairing alone.
	Extra func() any
	// Admit is what the app keeps of an offer, or why it refuses it.
	Admit func(r *http.Request, b Body) (Offer, *pairing.Refusal)

	// Pairings keeps what the Answer pairs.
	Pairings Pairings
	// Moved follows the peer that holds a token to where it now says it
	// listens, nil for an app that does not.
	Moved func(secret, advertised, source string)

	// Checks serves the route a peer asks at its start whether its pairing
	// still holds.
	Checks bool
	// ShowsURL adds the address a peer gave to the log line of its offer.
	ShowsURL bool
}

// Routes takes the routes a peer calls, which hold no lock and check their
// callers themselves.
type Routes interface {
	Unguarded(pattern string, h http.HandlerFunc)
}

func (a *Answer) Register(rt Routes) {
	rt.Unguarded("POST "+pair.PathRequest, a.Request)
	rt.Unguarded("GET "+pair.PathStatus, a.Status)
	rt.Unguarded("POST "+pair.PathRemove, a.Remove)
	if a.Checks {
		rt.Unguarded("POST "+pair.PathCheck, a.Check)
	}
}

func (a *Answer) cors(w http.ResponseWriter, r *http.Request) bool {
	return a.CORS == nil || a.CORS(w, r)
}

func (a *Answer) local(r *http.Request) bool { return a.Local != nil && a.Local(r) }

func (a *Answer) target(o Offer) string {
	if a.Target != nil {
		return a.Target(o)
	}
	return o.Address()
}

func (a *Answer) moved(secret, advertised, source string) {
	if a.Moved != nil {
		a.Moved(secret, advertised, source)
	}
}

func refuse(w http.ResponseWriter, f *pairing.Refusal) {
	httpx.WriteError(w, f.Status, f.Code, f.Msg)
}

func (a *Answer) Request(w http.ResponseWriter, r *http.Request) {
	if !a.cors(w, r) {
		return
	}
	var b Body
	var f *pairing.Refusal
	if a.Extra != nil {
		b.Extra = a.Extra()
		x := withExtra{&b}
		f = pairing.DecodeOffer(w, r, &x)
	} else {
		f = pairing.DecodeOffer(w, r, &b.Request)
	}
	if f != nil {
		refuse(w, f)
		return
	}
	o, f := a.Admit(r, b)
	if f != nil {
		refuse(w, f)
		return
	}
	o.Repair = a.Pairings.Paired(o.Paired())
	o.PrivateSource = privateSource(r)
	o.Auto = a.autoApproves(r, o)
	accepted, f := a.Pairs.Take(o)
	if f != nil {
		refuse(w, f)
		return
	}
	if a.ShowsURL {
		logx.Infof("pairing: request from %s (%s)", o.Paired(), b.URL)
	} else {
		logx.Infof("pairing: request from %s", o.Paired())
	}
	if o.Auto {
		a.Pairs.SetState(accepted.RequestID, pair.Approved)
		logx.Infof("pairing: approved request %s from %s without a click", accepted.RequestID, o.Source)
	}
	httpx.WriteJSON(w, http.StatusOK, accepted)
}

// Status answers a peer's poll; the token rides only the poll whose claim
// wins.
func (a *Answer) Status(w http.ResponseWriter, r *http.Request) {
	if !a.cors(w, r) {
		return
	}
	body, f := a.Pairs.Poll(r.URL.Query().Get("id"), a.Pairings.Mint)
	if f != nil {
		refuse(w, f)
		return
	}
	if body.Token != "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

// Remove ends the pairing of the peer that calls, here only: calling the
// peer back would loop.
func (a *Answer) Remove(w http.ResponseWriter, r *http.Request) {
	if !a.cors(w, r) {
		return
	}
	who, err := a.Pairings.Unpair(r)
	if who == "" {
		refuse(w, pairing.ErrNoToken)
		return
	}
	if err != nil {
		refuse(w, &pairing.Refusal{Status: http.StatusInternalServerError, Code: pair.CodeRemoveFailed, Msg: err.Error()})
		return
	}
	logx.Infof("pairing: %s removed the pairing remotely", who)
	httpx.WriteJSON(w, http.StatusOK, pair.Status{Status: pair.Removed})
}

// Check answers a peer that asks at its start whether its pairing still
// holds: a 401 tells it to offer again. It also says where it listens now:
// a new port, or a new host.
func (a *Answer) Check(w http.ResponseWriter, r *http.Request) {
	if !a.cors(w, r) {
		return
	}
	secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if a.Pairings.Holder(secret) == "" {
		refuse(w, pairing.ErrNoToken)
		return
	}
	var body pair.Request
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	if u, err := url.Parse(body.URL); err != nil || u.Host == "" {
		body.URL = ""
	}
	a.moved(secret, body.URL, session.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, pair.Status{Status: pair.Approved})
}

// Note wraps a route a peer calls with its own token, so a peer whose
// address changed, a recreated container's, is followed without a re-pair.
func (a *Answer) Note(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			a.moved(secret, "", session.ClientIP(r))
		}
		next(w, r)
	}
}

// A plugin is never approved without a click: its open pages run with the
// user's session, and that consent stays a click.
func (a *Answer) companion(app string) bool { return slices.Contains(a.Companions, app) }

// A re-pair waits on its card: the window adds a peer, it does not replace
// the one already paired.
func (a *Answer) windowApproves(o Offer) bool {
	return a.Window != nil && o.PrivateSource && !o.Repair && !a.Window.closesAt().IsZero()
}

// The peer must answer at the address the app will call.
func (a *Answer) reaches(ctx context.Context, o Offer) bool {
	base := a.target(o)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !reachable(ctx, base) {
		logx.Infof("pairing: %s is unreachable at %q; its request waits for a click", o.Paired(), base)
		return false
	}
	return true
}

// On a desktop an offer from this machine is approved at any time: a
// process on the same account can read the config and its tokens anyway.
func (a *Answer) autoApproves(r *http.Request, o Offer) bool {
	if !a.companion(o.App) || !a.local(r) && !a.windowApproves(o) {
		return false
	}
	return a.reaches(r.Context(), o)
}

func (a *Answer) approveWaiting(ctx context.Context) {
	var wg sync.WaitGroup
	for _, o := range a.Pairs.ListPending() {
		o.Repair = a.Pairings.Paired(o.Paired())
		if !a.companion(o.App) || !a.windowApproves(o) {
			continue
		}
		wg.Go(func() {
			if a.reaches(ctx, o) && a.Pairs.SetState(o.ID, pair.Approved) {
				a.Window.Approve(o.ID)
				logx.Infof("pairing: approved request %s from %s without a click", o.ID, o.Source)
			}
		})
	}
	wg.Wait()
}

// Toggle opens the window for WindowLength, approving what already waits,
// or closes it; source is who asked. It returns the line to show.
func (a *Answer) Toggle(ctx context.Context, open bool, source string) string {
	if !open {
		a.Window.Close()
		logx.Infof("pairing: window closed from %s", source)
		return "Pairings closed."
	}
	a.Window.Open(WindowLength)
	logx.Infof("pairing: window opened for %s from %s", WindowLength, source)
	a.approveWaiting(ctx)
	return "Accepting pairings for 10 minutes."
}

// Pending lists the offers waiting for a click as rows of the requests
// table. cell, when set, draws an offer's own column, and leaves out one it
// answers false for.
func (a *Answer) Pending(cell func(Offer) (template.HTML, bool)) []Row {
	var rows []Row
	for _, o := range a.Pairs.ListPending() {
		row := Row{ID: o.ID, App: o.App, Version: o.Version, Source: o.Source, Scopes: o.Scopes, Repair: o.Repair, ExpiresAt: o.ExpiresAt()}
		if cell != nil {
			var ok bool
			if row.Cell, ok = cell(o); !ok {
				continue
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// Minted notes an offer's token went out: the window's trace keeps the
// pairings it made, and drops the one a click replaced.
func (a *Answer) Minted(o Offer) {
	if a.Window == nil {
		return
	}
	if o.Auto || a.Window.Approved(o.ID) {
		a.Window.Record(o)
	} else {
		a.Window.Forget(o.Paired())
	}
}
