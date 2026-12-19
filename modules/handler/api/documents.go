package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/interlinked-project/clan/modules/client/document"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// charter answers with the charter as a document: the sections the caller
// may read, and for the others their hash and no content.
func (s *Served) charter(w http.ResponseWriter, r *http.Request) {
	who, err := s.caller(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	i, err := s.Clan.Info(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	d, err := document.Load(r.Context(), s.Texts, i.Charter.Fingerprint, who)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// the contract's number is the charter's version
	d.Version = i.Charter.Version
	reply(w, d)
}

func (s *Served) proposalOf(r *http.Request) (votes.Proposal, error) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		return votes.Proposal{}, errors.New("bad number")
	}
	return s.Votes.Proposal(r.Context(), n)
}

func failProposal(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, votes.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err.Error() == "bad number":
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

// proposalText is the proposal's own text, a document.
func (s *Served) proposalText(w http.ResponseWriter, r *http.Request) {
	who, err := s.caller(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	p, err := s.proposalOf(r)
	if err != nil {
		failProposal(w, err)
		return
	}
	d, err := document.Load(r.Context(), s.Texts, p.Fingerprint, who)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	reply(w, d)
}

type item struct {
	Index       int               `json:"index"`
	Fingerprint string            `json:"fingerprint"`
	Title       string            `json:"title,omitempty"`
	Document    document.Document `json:"document"`
}

// items answers with each item of a proposal as a document.
func (s *Served) items(w http.ResponseWriter, r *http.Request) {
	who, err := s.caller(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	p, err := s.proposalOf(r)
	if err != nil {
		failProposal(w, err)
		return
	}
	list := []item{}
	for i, fp := range p.Items {
		d, err := document.Load(r.Context(), s.Texts, fp, who)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		list = append(list, item{i, fp, d.Title(), d})
	}
	reply(w, map[string]any{"items": list})
}
