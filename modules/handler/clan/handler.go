// Package clan serves the reads of the clan contract over HTTP.
package clan

import (
	"encoding/json"
	"net/http"

	"github.com/interlinked-project/clan/modules/client/clan"
)

// Handler serves, below whatever path it is mounted at:
//
//	GET /members             the accounts of all members
//	GET /members/{account}   one member
//	GET /invitations         the invitations that are open
//
// The clan's info and charter are served by package api: they need the
// entry record and documents.
func Handler(l clan.Ledger) http.Handler {
	s := &server{l}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /members", s.members)
	mux.HandleFunc("GET /members/{account}", s.member)
	mux.HandleFunc("GET /invitations", s.invitations)
	return mux
}

type server struct{ l clan.Ledger }

func (s *server) invitations(w http.ResponseWriter, r *http.Request) {
	list, err := s.l.Invitations(r.Context())
	if list == nil {
		list = []clan.Invitation{}
	}
	reply(w, map[string]any{"invitations": list}, err)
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
