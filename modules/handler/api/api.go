// Package api is the one API an operator serves for a clan and its votes:
// reads from the ledger and storage, writes that the member signs and the
// operator only relays, and a feed of notices for a bot.
//
// The operator holds no key, no data and no secret. Every answer is read
// from the ledger or from storage, so a client may ask a second operator and
// compare.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/interlinked-project/clan/modules/client/clan"
	clanhttp "github.com/interlinked-project/clan/modules/handler/clan"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
	voteshttp "github.com/interlinked-project/clan/votes/modules/handler/votes"
)

// Notice is something a bot may tell members. Times are seconds.
type Notice struct {
	Cursor string         `json:"cursor"`
	Type   string         `json:"type"`
	At     int64          `json:"at"`
	Data   map[string]any `json:"data"`
}

// Notices reads what the contracts announced, oldest first. A notice of
// type vote_opened carries when voting ends and when revealing ends: a bot
// sets its own reminders from those, so the operator keeps no timers.
type Notices interface {
	Since(
		ctx context.Context, cursor string, limit int,
	) ([]Notice, string, error)
}

// Built is a call made ready to sign. XDR is opaque: the page hands it back
// with the signature. Challenge, in hex, is what a passkey must sign.
type Built struct {
	XDR       string
	Challenge string
}

// Builder turns a call into something ready to sign. It may be left out;
// the call and the words are served anyway.
type Builder interface {
	Build(ctx context.Context, account string, c Call) (Built, error)
}

// Relayer submits what a member signed and returns the transaction hash.
type Relayer interface {
	Relay(ctx context.Context, s Signed) (string, error)
}

// Gate decides who may put a file in. It is given what the member signed
// for exactly that file: Call is the clan's `prove` for the file's
// fingerprint. It may be left out, and then anyone may (the demo).
type Gate interface {
	Allow(ctx context.Context, s Signed) error
}

// Prepared is what the operator hands back for a request.
type Prepared struct {
	ID    string `json:"id"`
	Call  Call   `json:"call"`
	Words string `json:"words"`
	XDR   string `json:"xdr,omitempty"`
	// Challenge is what a passkey signs, in hex.
	Challenge string `json:"challenge,omitempty"`
}

// Signed is what the member returns. The operator cannot change it: the
// signature covers the transaction.
type Signed struct {
	Account   string `json:"account"`
	Call      Call   `json:"call"`
	XDR       string `json:"xdr,omitempty"`
	Signature string `json:"signature,omitempty"`
}

// Services is everything the API reads or uses.
type Services struct {
	ClanID  string
	VotesID string
	Clan    clan.Ledger
	Votes   votes.Ledger
	Texts   votes.TextStore
	Notices Notices
	Builder Builder // optional
	Relay   Relayer
	Gate    Gate // optional
}

// New serves, under /api/v1:
//
//	clan/{clan}/...    see the clan handler
//	votes/{votes}/...  see the votes handler
//	texts              POST the bytes, get their fingerprint (see texts.go)
//	texts/{hash}       GET the stored bytes as JSON, checked against the hash
//	notices            ?since=<cursor>&limit=<n>
//	tx/prepare         POST a Request, get a Prepared
//	tx/relay           POST a Signed, get {"hash": ...}
func New(s Services) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/v1/clan/"+s.ClanID+"/", http.StripPrefix(
		"/api/v1/clan/"+s.ClanID, clanhttp.Handler(s.Clan, s.Texts)))
	mux.Handle("/api/v1/votes/"+s.VotesID+"/", http.StripPrefix(
		"/api/v1/votes/"+s.VotesID, voteshttp.Handler(s.Votes, s.Texts)))
	mux.HandleFunc("POST /api/v1/texts", s.putText)
	mux.HandleFunc("GET /api/v1/texts/{fingerprint}", s.getText)
	mux.HandleFunc("GET /api/v1/notices", s.notices)
	mux.HandleFunc("POST /api/v1/tx/prepare", s.prepare)
	mux.HandleFunc("POST /api/v1/tx/relay", s.relay)
	return cors(mux)
}

// cors lets a page served from another operator's address read the API.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Services) notices(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	list, next, err := s.Notices.Since(
		r.Context(), r.URL.Query().Get("since"), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if list == nil {
		list = []Notice{}
	}
	reply(w, map[string]any{"notices": list, "cursor": next})
}

func (s *Services) prepare(w http.ResponseWriter, r *http.Request) {
	var req Request
	if err := json.NewDecoder(
		http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	call, words, err := s.plain(req)
	if err == nil {
		err = s.check(r.Context(), req)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	raw, _ := json.Marshal(call)
	sum := sha256.Sum256(append([]byte(req.Account), raw...))
	p := Prepared{ID: hex.EncodeToString(sum[:8]), Call: call, Words: words}
	if s.Builder != nil {
		b, err := s.Builder.Build(r.Context(), req.Account, call)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		p.XDR, p.Challenge = b.XDR, b.Challenge
	}
	reply(w, p)
}

// check refuses, before the member signs, what the contract would refuse.
// It reads only the ledger.
func (s *Services) check(ctx context.Context, r Request) error {
	switch r.Do {
	case "reveal":
		return s.checkReveal(ctx, r)
	case "commit", "publish":
		_, ok, err := s.Clan.Member(ctx, r.Account)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("you are not a member of this clan")
		}
	}
	return nil
}

func (s *Services) checkReveal(ctx context.Context, r Request) error {
	have, ok, err := s.Votes.Ballot(ctx, r.ID, r.Account)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("you have no committed ballot on this proposal")
	}
	m, _, err := s.Clan.Member(ctx, r.Account)
	if err != nil {
		return err
	}
	if len(r.Amounts) > 0 && !votes.Within(r.Amounts, m.Weight) {
		return fmt.Errorf("these amounts are more than your weight of %d",
			m.Weight)
	}
	var salt [32]byte
	b, _ := hex.DecodeString(r.Salt)
	copy(salt[:], b)
	h, err := votes.BallotHash(uint32(r.ID), r.Account, r.Amounts, salt)
	if err != nil {
		return err
	}
	if hex.EncodeToString(h[:]) != have {
		return errors.New(
			"these amounts and this salt are not what you committed")
	}
	return nil
}

func (s *Services) relay(w http.ResponseWriter, r *http.Request) {
	var sg Signed
	if err := json.NewDecoder(
		http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&sg); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	hash, err := s.Relay.Relay(r.Context(), sg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	reply(w, map[string]string{"hash": hash})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
