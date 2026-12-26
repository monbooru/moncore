// Package link pairs an app with a peer, from either side: the offers it
// answers and the window that approves them, the offer it makes, and the
// footer light that shows the link.
package link

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed templates
var embedded embed.FS

// Templates are the light, the notices and the pairing tables, under link/.
var Templates = func() fs.FS {
	sub, err := fs.Sub(embedded, "templates")
	if err != nil {
		panic(err)
	}
	return sub
}()

// Anything but these connection words reads as still checking.
const (
	ConnOK           = "ok"
	ConnPaused       = "paused"
	ConnRejected     = "rejected"
	ConnDown         = "down"
	ConnUnconfigured = "unconfigured"
)

type Light struct {
	Peer     string
	Href     string
	Conn     string
	Version  string
	Mismatch string
	// Why the controls that need the peer are off; empty while they are on.
	OffReason string
	StatusURL string
	PauseURL  string
	ResumeURL string
	// Sent back on each poll for the app's own use.
	Seen string
	// Polls a second after the swap as well as every 15 s.
	CheckNow bool
	// Without a pairing the light polls but shows nothing.
	Paired bool
}

// Requests feeds link/requests: Approve and Deny post to
// Route/<id>/approve and /deny, and the answer replaces the element Target.
type Requests struct {
	Rows   []Row
	Route  string
	Target string
	// Extra heads a column of Cell, left out when empty.
	Extra string
}

type Row struct {
	ID, App, Version, Source string
	Scopes                   []string
	Repair                   bool
	ExpiresAt                time.Time
	Cell                     template.HTML
}

type Notice struct {
	Href  string
	Items []Item
	OOB   bool
}

type Item struct {
	App, Source, Version string
	Repair               bool
	ExpiresAt            time.Time
}

// Longer names are cut so the notice keeps the width its breakpoints
// were sized for.
const maxNoticeName = 16

func noticeName(name string) string {
	if r := []rune(name); len(r) > maxNoticeName {
		return string(r[:maxNoticeName-3]) + "..."
	}
	return name
}

func (n Notice) sorted() []Item {
	return slices.SortedStableFunc(slices.Values(n.Items), func(a, b Item) int { return strings.Compare(a.App, b.App) })
}

// Key changes whenever the requests do: a new offer always carries a new
// expiry.
func (n Notice) Key() string {
	parts := make([]string, 0, len(n.Items))
	for _, it := range n.sorted() {
		parts = append(parts, it.App+"@"+strconv.FormatInt(it.ExpiresAt.UnixNano(), 36))
	}
	return strings.Join(parts, ",")
}

func (n Notice) Text() string {
	switch len(n.Items) {
	case 0:
		return ""
	case 1:
		name := noticeName(n.Items[0].App)
		if n.Items[0].Repair {
			return name + " wants to re-pair"
		}
		return name + " wants to pair"
	}
	return fmt.Sprintf("%d pairing requests", len(n.Items))
}

func (n Notice) Title() string {
	parts := make([]string, 0, len(n.Items))
	for _, it := range n.sorted() {
		who := it.App
		if it.Version != "" {
			who += " " + it.Version
		}
		parts = append(parts, who+" from "+it.Source+", expires "+it.ExpiresAt.Format("15:04"))
	}
	return strings.Join(parts, "; ")
}

var Funcs = template.FuncMap{"minutesLeft": MinutesLeft}

func MinutesLeft(t time.Time) string {
	return fmt.Sprintf("%d min", max(1, int(math.Ceil(time.Until(t).Minutes()))))
}
