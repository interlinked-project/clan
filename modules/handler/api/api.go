// Package api is the one API an operator serves: about itself, about the
// clans it serves (each named in the path, with its votes behind it),
// reads from the ledger and Store, writes that the member signs and the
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
	"sort"
	"strconv"
	"sync"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/entry"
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

// Prepared is what the operator hands back for a request.
type Prepared struct {
	ID    string `json:"id"`
	Call  Call   `json:"call"`
	Words string `json:"words"`
	XDR   string `json:"xdr,omitempty"`
	// Challenge is what a passkey signs, in hex.
	Challenge string `json:"challenge,omitempty"`
	// Expires, for do: read, is until when (seconds) the proof may be used.
	Expires int64 `json:"expires,omitempty"`
}

// Signed is what the member returns. The operator cannot change it: the
// signature covers the transaction.
type Signed struct {
	Account   string `json:"account"`
	Call      Call   `json:"call"`
	XDR       string `json:"xdr,omitempty"`
	Signature string `json:"signature,omitempty"`
}

// Version is the version of this API.
const Version = 1

// Served is everything the API needs to serve one clan.
type Served struct {
	ClanID  string
	VotesID string
	Clan    clan.Ledger
	Votes   votes.Ledger
	// Texts is Store, read only: the API writes no text. A text is put in
	// Store by whoever may write there (see clan-api.md).
	Texts   votes.Text
	Entry   entry.Source
	Notices Notices
	Builder Builder // optional
	Relay   Relayer
	// Access proves who a caller is, for what only members may read.
	Access *Access
	// Copy, if set, serves this operator's copy of the clan's events at
	// /copy/, so another operator can take it over.
	Copy http.Handler

	once sync.Once
	mux  http.Handler
}

// Hub is the clans an operator serves.
type Hub interface {
	// IDs are the clan ids, in order.
	IDs() []string
	Get(id string) (*Served, bool)
}

// Fixed is a Hub of clans known at start.
type Fixed []*Served

// IDs implements Hub.
func (f Fixed) IDs() []string {
	ids := make([]string, len(f))
	for i, s := range f {
		ids[i] = s.ClanID
	}
	sort.Strings(ids)
	return ids
}

// Get implements Hub.
func (f Fixed) Get(id string) (*Served, bool) {
	for _, s := range f {
		if s.ClanID == id {
			return s, true
		}
	}
	return nil, false
}

// Services is what an operator serves.
type Services struct {
	// Operator is the operator's own account.
	Operator string
	Hub      Hub
}

// New serves, under /api/v1:
//
//	info             the operator: its account, blocks, version
//	clan             the clans it serves that let themselves be listed
//	clan/{id}/...    one clan: see Served.handler
//	votes/{id}/...   the Votes block's own API for that Votes contract
func New(s Services) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/info", s.info)
	mux.HandleFunc("GET /api/v1/clan", s.list)
	mux.HandleFunc("/api/v1/clan/{id}/", func(
		w http.ResponseWriter, r *http.Request,
	) {
		c, ok := s.Hub.Get(r.PathValue("id"))
		if !ok {
			http.Error(w, "no such clan here", http.StatusNotFound)
			return
		}
		http.StripPrefix("/api/v1/clan/"+c.ClanID, c.handler()).
			ServeHTTP(w, r)
	})
	mux.HandleFunc("/api/v1/votes/{id}/", func(
		w http.ResponseWriter, r *http.Request,
	) {
		id := r.PathValue("id")
		for _, cid := range s.Hub.IDs() {
			if c, _ := s.Hub.Get(cid); c != nil && c.VotesID == id {
				http.StripPrefix("/api/v1/votes/"+id,
					voteshttp.Handler(c.Votes, c.Texts)).ServeHTTP(w, r)
				return
			}
		}
		http.Error(w, "no such votes contract here", http.StatusNotFound)
	})
	return cors(mux)
}

// handler serves one clan, below /api/v1/clan/{id}:
//
//	info                         the entry record and the live numbers
//	members, members/{account}   the clan contract
//	invitations                  open invitations
//	charter                      the charter, a document
//	proposals, proposals/{n}...  the votes contract; items and text are
//	                             documents
//	notices                      ?since=<cursor>&limit=<n>
//	tx/prepare, tx/relay         the member's calls
//	copy/...                     this operator's copy of the events
func (s *Served) handler() http.Handler {
	s.once.Do(func() {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /info", s.clanInfo)
		mux.Handle("/members", clanhttp.Handler(s.Clan))
		mux.Handle("/members/", clanhttp.Handler(s.Clan))
		mux.Handle("/invitations", clanhttp.Handler(s.Clan))
		mux.HandleFunc("GET /charter", s.charter)
		v := voteshttp.Handler(s.Votes, s.Texts)
		mux.Handle("/proposals", v)
		mux.Handle("/proposals/", v)
		mux.HandleFunc("GET /proposals/{n}/items", s.items)
		mux.HandleFunc("GET /proposals/{n}/text", s.proposalText)
		mux.HandleFunc("GET /notices", s.notices)
		mux.HandleFunc("POST /tx/prepare", s.prepare)
		mux.HandleFunc("POST /tx/relay", s.relay)
		if s.Copy != nil {
			mux.Handle("/copy/", http.StripPrefix("/copy", s.Copy))
		}
		s.mux = mux
	})
	return s.mux
}

// cors lets a page served from another operator's address read the API.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers",
			"Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Served) notices(w http.ResponseWriter, r *http.Request) {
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

func (s *Served) prepare(w http.ResponseWriter, r *http.Request) {
	var req Request
	if err := json.NewDecoder(
		http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var (
		call    Call
		words   string
		expires int64
		err     error
	)
	if req.Do == "read" {
		call, words, expires, err = s.readCall(req)
	} else {
		call, words, err = s.plain(req)
	}
	if err == nil {
		err = s.check(r.Context(), req)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	raw, _ := json.Marshal(call)
	sum := sha256.Sum256(append([]byte(req.Account), raw...))
	p := Prepared{ID: hex.EncodeToString(sum[:8]), Call: call, Words: words,
		Expires: expires}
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
func (s *Served) check(ctx context.Context, r Request) error {
	switch r.Do {
	case "reveal":
		return s.checkReveal(ctx, r)
	case "commit", "read":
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

func (s *Served) checkReveal(ctx context.Context, r Request) error {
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

func (s *Served) relay(w http.ResponseWriter, r *http.Request) {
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
