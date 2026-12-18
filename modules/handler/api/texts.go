package api

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// MaxText is the most bytes one text may have. A text is a proposal, an
// item, a charter: words, and at most a picture.
const MaxText = 1 << 20

// putText keeps what a member publishes under its own fingerprint, which
// is what the ledger holds. The same bytes always give the same answer, so
// publishing twice is harmless, and nothing a member publishes can be
// changed later: a different text has a different fingerprint.
func (s *Services) putText(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxText))
	switch {
	case err != nil:
		http.Error(
			w, "too large: at most 1 MiB", http.StatusRequestEntityTooLarge)
		return
	case len(b) == 0:
		http.Error(w, "nothing to keep", http.StatusBadRequest)
		return
	}
	fp, err := s.Texts.Put(r.Context(), b)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"fingerprint": fp, "size": len(b),
	})
}

// getText serves stored bytes in the same JSON shape as a proposal's
// content, after checking them against the fingerprint asked for.
func (s *Services) getText(w http.ResponseWriter, r *http.Request) {
	fp := r.PathValue("fingerprint")
	b, ok, err := s.Texts.Get(r.Context(), fp)
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadGateway)
	case !ok:
		http.Error(w, "not stored here", http.StatusNotFound)
	case !votes.Check(fp, b):
		http.Error(w, "stored bytes do not match", http.StatusBadGateway)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(votes.Wrap(b))
	}
}
