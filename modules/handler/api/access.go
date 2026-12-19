package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/interlinked-project/clan/modules/client/document"
)

// proofLife is how long a member's proof may be used.
const proofLife = 10 * time.Minute

// Prover checks what a member signed for a proof, without sending
// anything: the network's own answer to the call. chain.Relay.Allow is one.
type Prover interface {
	Allow(ctx context.Context, s Signed) error
}

// Access proves who is asking, for what only members, or holders of a
// role, may read. The proof is a passkey's approval of the clan's `prove`
// call for a fresh fingerprint that only this operator can make (a keyed
// hash of the clan, the account and the expiry), so it cannot be replayed
// after it expires, on another clan, or for another account. `prove`
// changes nothing: a leaked proof gives a reader the same view for the
// minutes it lasts, and nothing else.
//
// Roles are not part of the proof. After it, the operator reads the
// member's record from the ledger: only a role a decision of the clan
// gave (the member's standing) counts, never one they declared.
type Access struct {
	// Secret is the operator's own random key. A restart changes it, and
	// proofs made before then stop working.
	Secret []byte
	// Prove is the network's check of the signed call. With none (the
	// demo) the account is taken as claimed: see Header.
	Prove Prover
	Now   func() time.Time
}

func (a *Access) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// fingerprint is what the member signs `prove` for.
func (a *Access) fingerprint(clanID, account string, expires int64) string {
	m := hmac.New(sha256.New, a.Secret)
	_, _ = fmt.Fprintf(m, "read|%s|%s|%d", clanID, account, expires)
	return hex.EncodeToString(m.Sum(nil))
}

// readCall is the call a member signs to read what members may read.
func (s *Served) readCall(r Request) (Call, string, int64, error) {
	if err := need(r.Account != "", "account"); err != nil {
		return Call{}, "", 0, err
	}
	if s.Access == nil {
		return Call{}, "", 0, errors.New("this operator has no proof to ask")
	}
	exp := s.Access.now().Add(proofLife).Unix()
	fp := s.Access.fingerprint(s.ClanID, r.Account, exp)
	return Call{s.ClanID, "prove", []any{r.Account, fp}}, fmt.Sprintf(
		"Show that you are a member, to read what only members may read "+
			"for the next %d minutes. Nothing is recorded on the ledger.",
		int(proofLife.Minutes())), exp, nil
}

// proof is what the caller puts in the Authorization header after
// `Member `, base64url encoded.
type proof struct {
	Account   string `json:"account"`
	Expires   int64  `json:"expires"`
	XDR       string `json:"xdr,omitempty"`
	Signature string `json:"signature,omitempty"`
}

var errProof = errors.New("the proof was refused")

// caller says who is asking. No Authorization header is a stranger, who
// may read the public sections. A header that does not hold up is an
// error, not a stranger: the caller would otherwise see less and not know
// why.
func (s *Served) caller(r *http.Request) (document.Caller, error) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return document.Caller{}, nil
	}
	kind, value, _ := strings.Cut(h, " ")
	var account string
	switch {
	case kind == "Demo" && s.Access != nil && s.Access.Prove == nil:
		if value == "" {
			return document.Caller{}, errProof
		}
		account = value
	case kind == "Member" && s.Access != nil && s.Access.Prove != nil:
		raw, err := base64.RawURLEncoding.DecodeString(value)
		var p proof
		if err != nil || json.Unmarshal(raw, &p) != nil {
			return document.Caller{}, errProof
		}
		a := s.Access
		now := a.now().Unix()
		if p.Expires <= now || p.Expires > now+int64(proofLife.Seconds()) {
			return document.Caller{}, fmt.Errorf("%w: it has expired", errProof)
		}
		call := Call{s.ClanID, "prove", []any{p.Account,
			a.fingerprint(s.ClanID, p.Account, p.Expires)}}
		err = a.Prove.Allow(r.Context(), Signed{Account: p.Account,
			Call: call, XDR: p.XDR, Signature: p.Signature})
		if err != nil {
			return document.Caller{}, fmt.Errorf("%w: %v", errProof, err)
		}
		account = p.Account
	default:
		return document.Caller{}, fmt.Errorf(
			"%w: %q is not a kind of proof here", errProof, kind)
	}
	m, ok, err := s.Clan.Member(r.Context(), account)
	if err != nil {
		return document.Caller{}, err
	}
	if !ok {
		return document.Caller{Account: account}, nil
	}
	return document.Caller{Account: account, Member: true,
		Standing: m.Standing}, nil
}

// proofHeader builds the header a member sends, for a page or a test.
func proofHeader(p proof) string {
	b, _ := json.Marshal(p)
	return "Member " + base64.RawURLEncoding.EncodeToString(b)
}

// ProofHeader is the Authorization header for a signed proof: what the
// page sends after the passkey signed the challenge `tx/prepare` gave for
// do: read.
func ProofHeader(account string, expires int64, xdr, signature string) string {
	return proofHeader(proof{account, expires, xdr, signature})
}
