package link

import (
	"cmp"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const WindowLength = 10 * time.Minute

// Auto is a pairing the window made. App is the key it is held under;
// Label is set for a labeled app.
type Auto struct {
	App, Label, Version, Source string
	Scopes                      []string
	At                          time.Time
	seen                        bool
}

// Window is the time the app approves its companions' offers without a
// click, and the pairings it made. Both live in memory: a restart closes
// it and forgets the trace.
type Window struct {
	mu     sync.Mutex
	closes time.Time
	made   []Auto
	waited map[string]bool
}

func (w *Window) Open(d time.Duration) {
	w.mu.Lock()
	w.closes = time.Now().Add(d)
	w.mu.Unlock()
}

func (w *Window) Close() {
	w.mu.Lock()
	w.closes = time.Time{}
	w.mu.Unlock()
}

// closesAt is zero while the window is closed.
func (w *Window) closesAt() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closes.After(time.Now()) {
		return time.Time{}
	}
	return w.closes
}

func (w *Window) Record(o Offer) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.made = slices.DeleteFunc(w.made, func(a Auto) bool { return a.App == o.Paired() })
	a := Auto{App: o.Paired(), Version: o.Version, Source: o.Source, Scopes: o.Scopes, At: time.Now()}
	if o.Labeled {
		a.Label = o.Name()
	}
	w.made = append(w.made, a)
}

// Approve notes the window approved the request id, which waited for it.
func (w *Window) Approve(id string) {
	w.mu.Lock()
	if w.waited == nil {
		w.waited = map[string]bool{}
	}
	w.waited[id] = true
	w.mu.Unlock()
}

// Approved says once whether the window approved the request id.
func (w *Window) Approved(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	ok := w.waited[id]
	delete(w.waited, id)
	return ok
}

func (w *Window) Forget(app string) {
	w.mu.Lock()
	w.made = slices.DeleteFunc(w.made, func(a Auto) bool { return a.App == app })
	w.mu.Unlock()
}

func (w *Window) List() []Auto {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.made)
}

func (w *Window) unseen() []Auto {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []Auto
	for _, a := range w.made {
		if !a.seen {
			out = append(out, a)
		}
	}
	return out
}

func (w *Window) MarkSeen() {
	w.mu.Lock()
	for i := range w.made {
		w.made[i].seen = true
	}
	w.mu.Unlock()
}

// AutoNotice leads to Href while pairings the window made are unseen;
// LabeledHref when every one is a labeled app's.
func (w *Window) AutoNotice(href, labeledHref string) AutoNotice {
	n := AutoNotice{Href: href, Items: w.unseen()}
	if len(n.Items) > 0 && !slices.ContainsFunc(n.Items, func(a Auto) bool { return a.Label == "" }) {
		n.Href = labeledHref
	}
	return n
}

func forwardedHop(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

// Behind a proxy every source reads as the proxy's, so a forwarded offer
// waits on a card.
func privateSource(r *http.Request) bool {
	if forwardedHop(r) {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback())
}

func countdown(until time.Time) string {
	left := max(0, int(time.Until(until).Round(time.Second).Seconds()))
	return fmt.Sprintf("%d:%02d", left/60, left%60)
}

type AutoNotice struct {
	Href  string
	Items []Auto
	OOB   bool
}

func (n AutoNotice) Text() string {
	switch len(n.Items) {
	case 0:
		return ""
	case 1:
		return noticeName(cmp.Or(n.Items[0].Label, n.Items[0].App)) + " paired automatically"
	}
	return fmt.Sprintf("%d apps paired automatically", len(n.Items))
}

func (n AutoNotice) Title() string {
	parts := make([]string, 0, len(n.Items))
	for _, a := range n.Items {
		parts = append(parts, a.App+" from "+a.Source+" at "+a.At.Format("15:04"))
	}
	return strings.Join(parts, "; ")
}

func (n AutoNotice) Key() string {
	if len(n.Items) == 0 {
		return ""
	}
	return fmt.Sprintf("|%d@%d", len(n.Items), n.Items[len(n.Items)-1].At.UnixNano())
}

// Panel feeds link/panel, the pairing block of a settings page: the
// window, what it paired, and the requests that wait.
type Panel struct {
	// ID is the block's element, Poll the address it polls, Toggle where the
	// window opens and closes.
	ID, Poll, Toggle, Hint string
	Requests               Requests
	// Paired and PairKey are sent back on each poll.
	Paired     string
	Notice     *Notice
	PairKey    string
	AutoPaired []AutoRow
	WindowSecs int
	WindowLeft string
	OOB        bool
}

type AutoRow struct {
	Auto
	Revoke Revoke
}

// Revoke is the form that ends a pairing: where it posts, the element its
// answer replaces, and the words of its confirm dialog.
type Revoke struct{ URL, Target, Confirm, OK, Danger string }

// Fill sets the window's part of p and its rows, each with the form revoke
// gives it.
func (w *Window) Fill(p *Panel, revoke func(Auto) Revoke) {
	for _, a := range w.List() {
		p.AutoPaired = append(p.AutoPaired, AutoRow{a, revoke(a)})
	}
	if closes := w.closesAt(); !closes.IsZero() {
		p.WindowSecs = int(time.Until(closes).Round(time.Second).Seconds())
		p.WindowLeft = countdown(closes)
	}
}
