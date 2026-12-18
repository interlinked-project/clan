// Package votes serves the reads of the votes contract over HTTP. It holds
// no data: every answer comes from the ledger or from storage.
package votes

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// Handler serves, below whatever path it is mounted at:
//
//	GET /proposals                       how many, and the newest ones
//	                                     (?limit=, ?before=<id>, ?status=)
//	GET /proposals/{n}                   one proposal
//	GET /proposals/{n}/info              the content members read, as JSON
//	GET /proposals/{n}/items             each item: title and content
//	GET /proposals/{n}/ballots           who sealed; what revealed ones gave
//	GET /proposals/{n}/ballot/{account}  a member's committed fingerprint
func Handler(l votes.Ledger, texts votes.Text) http.Handler {
	s := &server{l, texts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /proposals", s.count)
	mux.HandleFunc("GET /proposals/{n}", s.one)
	mux.HandleFunc("GET /proposals/{n}/info", s.info)
	mux.HandleFunc("GET /proposals/{n}/items", s.items)
	mux.HandleFunc("GET /proposals/{n}/ballots", s.ballots)
	mux.HandleFunc("GET /proposals/{n}/ballot/{account}", s.ballot)
	return mux
}

type server struct {
	l     votes.Ledger
	texts votes.Text
}

// summary is one line of the list: what a page needs to place a proposal
// in time. Everything else is one call away.
type summary struct {
	ID          int    `json:"id"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Fingerprint string `json:"fingerprint"`
	Proposer    string `json:"proposer"`
	Opens       int64  `json:"opens"`
	Ends        int64  `json:"ends"`
	RevealEnds  int64  `json:"reveal_ends"`
	// Due is the next moment something is due: the end of voting, then
	// the end of revealing; 0 when nothing is waiting for time.
	Due int64 `json:"due"`
}

func due(p votes.Proposal) int64 {
	switch p.Status {
	case votes.Scheduled:
		return p.Opens
	case votes.Voting:
		return p.Ends
	case votes.Revealing:
		return p.RevealEnds
	}
	return 0
}

// count answers with the number of proposals and a page of them, newest
// first (they are numbered in the order they were opened).
func (s *server) count(w http.ResponseWriter, r *http.Request) {
	n, err := s.l.Count(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	q := r.URL.Query()
	limit, before := 20, n
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 {
			fail(w, errBad)
			return
		}
		limit = min(limit, 100)
	}
	if v := q.Get("before"); v != "" {
		if before, err = strconv.Atoi(v); err != nil {
			fail(w, errBad)
			return
		}
	}
	list := []summary{}
	for id := min(before, n) - 1; id >= 0 && len(list) < limit; id-- {
		p, err := s.l.Proposal(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		if st := q.Get("status"); st != "" && st != string(p.Status) {
			continue
		}
		list = append(list, summary{
			p.ID, p.Kind, string(p.Status), p.Fingerprint, p.Proposer,
			p.Opens, p.Ends, p.RevealEnds, due(p),
		})
	}
	write(w, map[string]any{"count": n, "proposals": list})
}

func (s *server) one(w http.ResponseWriter, r *http.Request) {
	p, err := s.proposal(r)
	if err != nil {
		fail(w, err)
		return
	}
	write(w, p)
}

func (s *server) info(w http.ResponseWriter, r *http.Request) {
	p, err := s.proposal(r)
	if err != nil {
		fail(w, err)
		return
	}
	b, ok, err := s.texts.Get(r.Context(), p.Fingerprint)
	switch {
	case err != nil:
		fail(w, err)
	case !ok:
		http.Error(w, "the text is not in storage", http.StatusNotFound)
	case !votes.Check(p.Fingerprint, b):
		http.Error(
			w, "the text does not match its fingerprint",
			http.StatusBadGateway,
		)
	default:
		write(w, votes.Wrap(b))
	}
}

// item is what happens if one item wins, with its text if storage has it.
// State says: ok, missing (not stored) or mismatch (stored bytes do not
// hash to the fingerprint, so they are not served).
type item struct {
	Index       int            `json:"index"`
	Fingerprint string         `json:"fingerprint"`
	State       string         `json:"state"`
	Title       string         `json:"title,omitempty"`
	Content     *votes.Content `json:"content"`
}

func (s *server) items(w http.ResponseWriter, r *http.Request) {
	p, err := s.proposal(r)
	if err != nil {
		fail(w, err)
		return
	}
	list := []item{}
	for i, fp := range p.Items {
		it := item{Index: i, Fingerprint: fp, State: "missing"}
		b, ok, err := s.texts.Get(r.Context(), fp)
		switch {
		case err != nil:
			fail(w, err)
			return
		case ok && !votes.Check(fp, b):
			it.State = "mismatch"
		case ok:
			c := votes.Wrap(b)
			it.State, it.Title, it.Content = "ok", votes.Title(b), &c
		}
		list = append(list, it)
	}
	write(w, map[string]any{"items": list})
}

func (s *server) ballots(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		fail(w, errBad)
		return
	}
	list, err := s.l.Ballots(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	if list == nil {
		list = []votes.BallotInfo{}
	}
	write(w, map[string]any{"ballots": list})
}

func (s *server) ballot(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		fail(w, errBad)
		return
	}
	h, ok, err := s.l.Ballot(r.Context(), id, r.PathValue("account"))
	if err != nil {
		fail(w, err)
		return
	}
	write(w, map[string]any{"committed": ok, "fingerprint": h})
}

func (s *server) proposal(r *http.Request) (votes.Proposal, error) {
	id, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		return votes.Proposal{}, errBad
	}
	return s.l.Proposal(r.Context(), id)
}

var errBad = errors.New("bad number")

func write(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, votes.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, errBad):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}
