package pairing

import (
	"encoding/json"
	"net/http"
	"regexp"

	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

// A Refusal is a pairing route's error reply; each app writes it in its own
// error body.
type Refusal struct {
	Status    int
	Code, Msg string
}

func (r *Refusal) Error() string { return r.Msg }

const maxOfferBody = 1 << 16

var appNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// The name becomes a token's and a plugin's.
func ValidApp(name string) bool { return appNameRe.MatchString(name) }

// DecodeOffer reads an offer into dst, a pair.Request or a struct embedding
// one, and refuses one without an app or with a bad label. Like a
// json.Decoder, it reads the first value and leaves what follows.
func DecodeOffer[T any](w http.ResponseWriter, r *http.Request, dst *T) *Refusal {
	refuse := &Refusal{http.StatusBadRequest, monwire.CodeInvalidRequest, "app and a JSON body are required"}
	var raw json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOfferBody)).Decode(&raw); err != nil || json.Unmarshal(raw, dst) != nil {
		return refuse
	}
	var req pair.Request
	if json.Unmarshal(raw, &req) != nil || req.App == "" {
		return refuse
	}
	if req.Label != "" && !ValidApp(req.Label) {
		return &Refusal{http.StatusBadRequest, monwire.CodeInvalidRequest, "label must match [A-Za-z0-9_-]{1,32}"}
	}
	return nil
}

func (s *Store[T, P]) Take(req T) (pair.Accepted, *Refusal) {
	id, ok := s.Create(req)
	if !ok {
		return pair.Accepted{}, &Refusal{http.StatusTooManyRequests, pair.CodeTooMany, "too many pending pairing requests"}
	}
	return pair.Accepted{RequestID: id, Status: pair.Pending}, nil
}

// Poll answers a peer's status poll. Only the poll whose claim wins carries
// the token, minted then; a failed mint leaves the request for the next
// poll. A body with a token must not be cached.
func (s *Store[T, P]) Poll(id string, mint func(T) (string, error)) (pair.Status, *Refusal) {
	req, ok := s.Get(id)
	if !ok {
		return pair.Status{}, &Refusal{http.StatusNotFound, monwire.CodeNotFound, "unknown pairing request"}
	}
	if st := P(&req).request().State; st != pair.Approved {
		return pair.Status{Status: st}, nil
	}
	claimed, won := s.claim(id)
	if !won {
		return pair.Status{Status: pair.Approved}, nil
	}
	secret, err := mint(claimed)
	if err != nil {
		s.unclaim(id)
		return pair.Status{}, &Refusal{http.StatusInternalServerError, pair.CodeMintFailed, err.Error()}
	}
	s.Remove(id)
	return pair.Status{Status: pair.Approved, Token: secret}, nil
}

var ErrNoToken = &Refusal{http.StatusUnauthorized, monwire.CodeUnauthorized, "pairing token required"}
