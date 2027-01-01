package link

import (
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/logx"
)

// Pairings is where an Answer keeps the pairings it makes. A hook set on
// the Answer takes the place of the method of the same name.
type Pairings interface {
	Paired(key string) bool
	Mint(o Offer) (string, error)
	Unpair(r *http.Request) (string, error)
	Holder(secret string) string
}

// Tokens keeps an app's pairings in the API tokens of its settings: a
// pairing is the token its peer holds, paired under the peer's key.
type Tokens[C any] struct {
	Conf *config.Provider[C]
}

func (t Tokens[C]) list() apitoken.List { return t.Conf.Shared(t.Conf.Current()).Auth.Tokens }

func (t Tokens[C]) edit(fn func(tokens *apitoken.List)) error {
	return t.Conf.Update(func(c *C) error {
		fn(&t.Conf.Shared(c).Auth.Tokens)
		return nil
	})
}

func (t Tokens[C]) Paired(key string) bool { return t.list().Paired(key) != nil }

// Mint replaces the token the peer held with one of the offer's scopes.
func (t Tokens[C]) Mint(o Offer) (string, error) {
	name := o.App
	if o.Labeled {
		name += " " + o.Name()
	}
	tok, secret := apitoken.New(name+" (paired)", o.Scopes)
	tok.Paired = o.Paired()
	if err := t.edit(func(tokens *apitoken.List) { *tokens = append(replacePaired(*tokens, tok.Paired), tok) }); err != nil {
		return "", err
	}
	logx.Infof("pairing: issued token to %s", tok.Paired)
	return secret, nil
}

// Unpair removes the token the call is made with.
func (t Tokens[C]) Unpair(r *http.Request) (string, error) {
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok := t.list().ByHash(apitoken.Hash(secret))
	if !ok || tok == nil || tok.Paired == "" {
		return "", nil
	}
	id := tok.ID
	return tok.Paired, t.edit(func(tokens *apitoken.List) { tokens.Remove(id) })
}

func (t Tokens[C]) Holder(secret string) string {
	if tok := t.list().ByHash(apitoken.Hash(secret)); tok != nil {
		return tok.Paired
	}
	return ""
}

// Keep is an Ask's Keep: the token handed to peer replaces the one it held,
// and put stores the one it issued, in one save.
func (t Tokens[C]) Keep(peer string, put func(c *C, issued string)) func(issued string, handed apitoken.Token) error {
	return func(issued string, handed apitoken.Token) error {
		return t.Conf.Update(func(c *C) error {
			tokens := &t.Conf.Shared(c).Auth.Tokens
			*tokens = append(replacePaired(*tokens, peer), handed)
			put(c, issued)
			return nil
		})
	}
}

func replacePaired(tokens apitoken.List, key string) apitoken.List {
	return slices.DeleteFunc(tokens, func(t apitoken.Token) bool { return t.Paired == key })
}
