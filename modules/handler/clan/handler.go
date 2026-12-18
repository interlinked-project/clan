// Package clan serves the reads of the clan contract over HTTP.
package clan

import (
	"encoding/json"
	"net/http"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// Handler serves, below whatever path it is mounted at:
//
//	GET /info                the charter, member count, weight, votes contract
//	GET /members             the accounts of all members
//	GET /members/{account}   one member
//	GET /invitations         the invitations that are open
//	GET /charter             the charter: version, fingerprint and its text
func Handler(l clan.Ledger, texts votes.Text) http.Handler {
	s := &server{l, texts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /info", s.info)
	mux.HandleFunc("GET /members", s.members)
	mux.HandleFunc("GET /members/{account}", s.member)
	mux.HandleFunc("GET /invitations", s.invitations)
	mux.HandleFunc("GET /charter", s.charter)
	return mux
}

type server struct {
	l     clan.Ledger
	texts votes.Text
}

func (s *server) invitations(w http.ResponseWriter, r *http.Request) {
	list, err := s.l.Invitations(r.Context())
	if list == nil {
		list = []clan.Invitation{}
	}
	reply(w, map[string]any{"invitations": list}, err)
}

// charter answers with the version and fingerprint the contract holds and
// the text, if storage has it and it hashes to the fingerprint. State is
// ok, missing or mismatch, as for the items of a proposal.
func (s *server) charter(w http.ResponseWriter, r *http.Request) {
	i, err := s.l.Info(r.Context())
	if err != nil {
		reply(w, nil, err)
		return
	}
	out := map[string]any{
		"version": i.Charter.Version, "fingerprint": i.Charter.Fingerprint,
		"state": "missing", "content": nil,
	}
	b, ok, err := s.texts.Get(r.Context(), i.Charter.Fingerprint)
	switch {
	case err != nil:
		reply(w, nil, err)
		return
	case ok && !votes.Check(i.Charter.Fingerprint, b):
		out["state"] = "mismatch"
	case ok:
		out["state"], out["content"] = "ok", votes.Wrap(b)
	}
	reply(w, out, nil)
}

func (s *server) info(w http.ResponseWriter, r *http.Request) {
	i, err := s.l.Info(r.Context())
	reply(w, i, err)
}

func (s *server) members(w http.ResponseWriter, r *http.Request) {
	list, err := s.l.Members(r.Context())
	reply(w, map[string]any{"members": list}, err)
}

func (s *server) member(w http.ResponseWriter, r *http.Request) {
	m, ok, err := s.l.Member(r.Context(), r.PathValue("account"))
	if err == nil && !ok {
		http.Error(w, "not a member", http.StatusNotFound)
		return
	}
	reply(w, m, err)
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
