package link

import (
	"cmp"
	"net"
	"net/url"
	"strings"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire"
)

// Offer is a peer's pairing request as the answering app keeps it.
type Offer struct {
	pairing.Request
	Repair bool
	// Auto is an offer approved on arrival, with no click.
	Auto          bool
	PrivateSource bool
	// Labeled is an app that pairs one peer per label.
	Labeled bool
	// Extra is what the app keeps of the offer beyond the words of a
	// pairing.
	Extra any
}

// Address is where the app will call the peer once paired.
func (o Offer) Address() string { return CallbackURL(o.URL, o.Source) }

// Paired is the key the pairing is held under.
func (o Offer) Paired() string {
	if o.Labeled {
		return Key(o.App, o.Name())
	}
	return o.App
}

// Name is what a labeled peer pairs under: its label, else its app.
func (o Offer) Name() string { return cmp.Or(o.Label, o.App) }

type Store = pairing.Store[Offer, *Offer]

func NewStore() *Store { return pairing.NewStore[Offer]() }

// A labeled app pairs one peer per label, its token paired under Key.
func Key(app, label string) string { return app + ":" + label }

func Label(app, paired string) (string, bool) {
	name, ok := strings.CutPrefix(paired, app+":")
	if !ok {
		return "", false
	}
	return name, true
}

// A peer advertises its own base_url, whose host (usually localhost) means
// nothing from here; the request's source is where it can be reached.
func CallbackURL(advertised, source string) string {
	source = strings.TrimSpace(source)
	u, err := url.Parse(strings.TrimSpace(advertised))
	if err != nil || u.Host == "" || source == "" {
		return advertised
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(source, port)
	} else if strings.Contains(source, ":") {
		u.Host = "[" + source + "]"
	} else {
		u.Host = source
	}
	return u.String()
}

// GrantedScopes is what an offer asking for requested gets of all: the
// request stores the grant, so the approval card shows what the token will
// carry.
func GrantedScopes(requested, all []string) []string {
	if scopes := apitoken.Filter(requested, all); len(scopes) > 0 {
		return scopes
	}
	return []string{monwire.ScopeRead, monwire.ScopeWrite}
}
