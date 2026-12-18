// Package votes is the client of the votes contract: what a proposal looks
// like, how a member makes the fingerprint of a ballot, and how to read
// proposals from any ledger.
package votes

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

// Scale is one whole weight in the hundredths a ballot is written in.
const Scale = 100

// ErrNotFound means there is no proposal by that number.
var ErrNotFound = errors.New("no such proposal")

// Status is where a proposal stands.
type Status string

const (
	Scheduled Status = "scheduled"
	Voting    Status = "voting"
	Revealing Status = "revealing"
	Closed    Status = "closed"
	Passed    Status = "passed"
	Failed    Status = "failed"
	Used      Status = "used"
)

// Rule is how one kind of decision is counted.
type Rule struct {
	// Threshold is majority, two_thirds, all or order.
	Threshold  string `json:"threshold"`
	QuorumPct  int    `json:"quorum_pct"`
	MinMembers int    `json:"min_members"`
}

// Proposal is one proposal as the ledger holds it. Times are seconds.
type Proposal struct {
	ID          int    `json:"id"`
	Kind        string `json:"kind"`
	Fingerprint string `json:"fingerprint"` // of the text, in hex
	// Items are the fingerprints, in hex, of what happens if each wins.
	Items    []string `json:"items"`
	Proposer string   `json:"proposer"`
	Subject  string   `json:"subject,omitempty"`
	// Opens is chosen by the proposer and may be in the past.
	Opens int64 `json:"opens"`
	// Made is when the proposal was made; later joiners cannot vote.
	Made       int64   `json:"made"`
	Ends       int64   `json:"ends"`
	RevealEnds int64   `json:"reveal_ends"`
	Rule       Rule    `json:"rule"`
	Total      int     `json:"total_weight"`
	Heads      int     `json:"members"`
	Status     Status  `json:"status"`
	Scores     []int64 `json:"scores"`
	TakingPart int     `json:"taking_part"`
	Revealed   int     `json:"revealed"`
	Order      []int   `json:"order"`
	Settled    []int   `json:"settled"`
	Passed     bool    `json:"passed"`
	Used       bool    `json:"used"`
	HasOrder   bool    `json:"counted"`
}

// Ledger reads the votes contract.
type Ledger interface {
	// Count is how many proposals have been opened.
	Count(ctx context.Context) (int, error)
	// Proposal fails with ErrNotFound when there is none by that number.
	Proposal(ctx context.Context, id int) (Proposal, error)
	// Ballot is the fingerprint, in hex, a member committed; false if none.
	Ballot(ctx context.Context, id int, who string) (string, bool, error)
	// Ballots lists who sealed a ballot on a proposal, and, for those who
	// revealed, what they gave. The contract keeps no list: an
	// implementation builds it from the committed and revealed events.
	Ballots(ctx context.Context, id int) ([]BallotInfo, error)
}

// BallotInfo is one member's ballot on one proposal. Amounts are nil until
// the member reveals; after that they are public (empty means abstained).
type BallotInfo struct {
	Account  string  `json:"account"`
	Hash     string  `json:"hash"`
	Revealed bool    `json:"revealed"`
	Amounts  []int32 `json:"amounts"`
}

// Text is what the proposal's fingerprint stands for, kept in storage.
type Text interface {
	Get(ctx context.Context, fingerprint string) ([]byte, bool, error)
}

// TextStore is storage a page may also write to. A text is kept under its
// own fingerprint, so anyone can check that what is served is what was
// stored, and the ledger never holds a text.
type TextStore interface {
	Text
	// Put keeps the bytes and returns their fingerprint, in hex.
	Put(ctx context.Context, text []byte) (string, error)
}

// Content is stored bytes as a page receives them: plain text as it is,
// anything else as base64, with the type the bytes look like. A page
// decodes, hashes the bytes and compares with the fingerprint.
type Content struct {
	Type     string `json:"type"`
	Encoding string `json:"encoding"` // utf8 or base64
	Data     string `json:"data"`
}

// Wrap puts stored bytes into a Content.
func Wrap(b []byte) Content {
	typ := http.DetectContentType(b)
	if utf8.Valid(b) && strings.HasPrefix(typ, "text/") {
		return Content{typ, "utf8", string(b)}
	}
	return Content{typ, "base64", base64.StdEncoding.EncodeToString(b)}
}

// Title is the first line of a text, trimmed and without a leading
// markdown mark, cut to 80 characters; empty for anything but text.
func Title(b []byte) string {
	if !utf8.Valid(b) {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "# \t"))
		if line != "" {
			if r := []rune(line); len(r) > 80 {
				return string(r[:80])
			}
			return line
		}
	}
	return ""
}

// Check says whether text really is what a proposal's fingerprint stands
// for, so a page need not trust the operator that served it.
func Check(fingerprint string, text []byte) bool {
	sum := sha256.Sum256(text)
	return fmt.Sprintf("%x", sum) == fingerprint
}

func u32(n uint32) xdr.ScVal {
	v := xdr.Uint32(n)
	return xdr.ScVal{Type: xdr.ScValTypeScvU32, U32: &v}
}

func i32(n int32) xdr.ScVal {
	v := xdr.Int32(n)
	return xdr.ScVal{Type: xdr.ScValTypeScvI32, I32: &v}
}

func vec(items ...xdr.ScVal) xdr.ScVal {
	v := xdr.ScVec(items)
	p := &v
	return xdr.ScVal{Type: xdr.ScValTypeScvVec, Vec: &p}
}

// address makes an account (G…) or contract (C…) address a value.
func address(a string) (xdr.ScVal, error) {
	var sc xdr.ScAddress
	switch {
	case len(a) > 0 && a[0] == 'C':
		raw, err := strkey.Decode(strkey.VersionByteContract, a)
		if err != nil {
			return xdr.ScVal{}, err
		}
		var id xdr.ContractId
		copy(id[:], raw)
		sc = xdr.ScAddress{
			Type:       xdr.ScAddressTypeScAddressTypeContract,
			ContractId: &id,
		}
	default:
		id, err := xdr.AddressToAccountId(a)
		if err != nil {
			return xdr.ScVal{}, err
		}
		sc = xdr.ScAddress{
			Type:      xdr.ScAddressTypeScAddressTypeAccount,
			AccountId: &id,
		}
	}
	return xdr.ScVal{Type: xdr.ScValTypeScvAddress, Address: &sc}, nil
}

// BallotHash is the fingerprint a member commits: the SHA-256 of the XDR of
// (proposal, member, amounts, salt). It must equal the contract's. Amounts
// are in hundredths of a weight; an empty list abstains. Keep the salt on
// the device until the reveal.
func BallotHash(
	id uint32, member string, amounts []int32, salt [32]byte,
) ([32]byte, error) {
	who, err := address(member)
	if err != nil {
		return [32]byte{}, err
	}
	list := make([]xdr.ScVal, len(amounts))
	for i, a := range amounts {
		list[i] = i32(a)
	}
	s := xdr.ScBytes(salt[:])
	return hashOf(vec(u32(id), who, vec(list...),
		xdr.ScVal{Type: xdr.ScValTypeScvBytes, Bytes: &s}))
}

// OrderHash is the fingerprint of a final order: what an executor passes
// when the decision's result is an order.
func OrderHash(order []uint32) ([32]byte, error) {
	list := make([]xdr.ScVal, len(order))
	for i, o := range order {
		list[i] = u32(o)
	}
	return hashOf(vec(list...))
}

func hashOf(v xdr.ScVal) ([32]byte, error) {
	raw, err := v.MarshalBinary()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

// Budget is how much a member of this weight may spend, for and against
// together, in hundredths.
func Budget(weight int) int { return weight * Scale }

// Within says whether the amounts fit a member's weight.
func Within(amounts []int32, weight int) bool {
	var spent int64
	for _, a := range amounts {
		if a < 0 {
			spent -= int64(a)
		} else {
			spent += int64(a)
		}
	}
	return spent <= int64(Budget(weight))
}
