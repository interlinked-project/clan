package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// MaxText is the most bytes one text may have. A text is a proposal, an
// item, a charter: words, and at most a picture.
const MaxText = 1 << 20

// Upload is how a member publishes when the operator has a Gate: the
// bytes (base64, of any type: text, picture, media) with the member's
// approval of the call that `tx/prepare` gave for their fingerprint.
type Upload struct {
	Account   string `json:"account"`
	Data      string `json:"data"`
	XDR       string `json:"xdr"`
	Signature string `json:"signature"`
}

// putText keeps what a member publishes under its own fingerprint, which
// is what the ledger holds. The same bytes always give the same answer, so
// publishing twice is harmless, and nothing a member publishes can be
// changed later: a different text has a different fingerprint. With a Gate
// only a member may publish: see Upload.
func (s *Services) putText(w http.ResponseWriter, r *http.Request) {
	// room for the bytes in base64 and the approval around them
	limit := int64(MaxText)
	if s.Gate != nil {
		limit = MaxText*4/3 + 1<<16
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	switch {
	case err != nil:
		http.Error(
			w, "too large: at most 1 MiB", http.StatusRequestEntityTooLarge)
		return
	case len(b) == 0:
		http.Error(w, "nothing to keep", http.StatusBadRequest)
		return
	}
	if s.Gate != nil {
		var code int
		if b, code, err = s.admit(r.Context(), b); err != nil {
			http.Error(w, err.Error(), code)
			return
		}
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

// admit reads an Upload and asks the Gate whether this member may put this
// file in. It returns the file's bytes.
func (s *Services) admit(
	ctx context.Context, body []byte,
) ([]byte, int, error) {
	var u Upload
	if err := json.Unmarshal(body, &u); err != nil || u.Account == "" {
		return nil, http.StatusUnauthorized, errors.New(
			"only a member may publish: sign the file's fingerprint " +
				"(tx/prepare, do publish) and send it with the file")
	}
	b, err := base64.StdEncoding.DecodeString(u.Data)
	if err != nil || len(b) == 0 || len(b) > MaxText {
		return nil, http.StatusBadRequest, errors.New(
			"data must be base64 of 1 byte to 1 MiB")
	}
	sum := sha256.Sum256(b)
	call := Call{s.ClanID, "prove", []any{
		u.Account, hex.EncodeToString(sum[:])}}
	err = s.Gate.Allow(ctx, Signed{Account: u.Account, Call: call,
		XDR: u.XDR, Signature: u.Signature})
	if err != nil {
		return nil, http.StatusForbidden, err
	}
	return b, 0, nil
}
