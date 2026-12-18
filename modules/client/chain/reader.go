package chain

import (
	"context"
	"errors"
	"strings"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/interlinked-project/clan/modules/client/submit"
	"github.com/interlinked-project/clan/votes/modules/client/scval"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
	"github.com/stellar/go/xdr"
)

// Reader reads the two contracts by simulating their view functions. A
// simulation changes nothing and costs nothing; the RPC answers it from the
// state of the newest ledger.
type Reader struct {
	RPC   *rpc.Client
	Clan  string
	Votes string
	// Source is an account that exists on the network. It signs nothing
	// and pays nothing; a simulation only needs one to name.
	Source string
}

func (r *Reader) view(
	ctx context.Context, contract, fn string, args ...xdr.ScVal,
) (any, error) {
	hf, err := submit.Invoke(contract, fn, args)
	if err != nil {
		return nil, err
	}
	t, err := submit.Unsigned(r.Source, 0, hf)
	if err != nil {
		return nil, err
	}
	sim, err := r.RPC.Simulate(ctx, t)
	if err != nil {
		return nil, err
	}
	if len(sim.Results) == 0 {
		return nil, errors.New("the simulation gave no result")
	}
	return scval.Decode(sim.Results[0].XDR)
}

// Info implements clan.Ledger.
func (r *Reader) Info(ctx context.Context) (clan.Info, error) {
	var in clan.Info
	n, err := r.view(ctx, r.Clan, "member_count")
	if err != nil {
		return in, err
	}
	w, err := r.view(ctx, r.Clan, "total_weight")
	if err != nil {
		return in, err
	}
	c, err := r.view(ctx, r.Clan, "charter")
	if err != nil {
		return in, err
	}
	v, err := r.view(ctx, r.Clan, "votes")
	if err != nil {
		return in, err
	}
	pair, _ := c.([]any)
	if len(pair) != 2 {
		return in, errors.New("the charter is not a pair")
	}
	in.Members, in.TotalWeight = whole(n), whole(w)
	in.Charter = clan.Charter{
		Version: whole(pair[0]), Fingerprint: text(pair[1])}
	in.Votes = text(v)
	return in, nil
}

// Member implements clan.Ledger.
func (r *Reader) Member(
	ctx context.Context, who string,
) (clan.Member, bool, error) {
	a, err := scv.Addr(who)
	if err != nil {
		return clan.Member{}, false, err
	}
	v, err := r.view(ctx, r.Clan, "member", a)
	if err != nil || v == nil {
		return clan.Member{}, false, err
	}
	m, _ := v.(map[string]any)
	w, err := r.view(ctx, r.Clan, "weight", a)
	if err != nil {
		return clan.Member{}, false, err
	}
	out := clan.Member{
		Account: who, Sponsor: text(m["sponsor"]), Since: int64(whole(
			m["since"])), Roles: clan.RoleNames(whole(m["roles"])),
		Weight: whole(w), Charter: whole(m["charter"]),
		Standing: standing(whole(m["standing"])),
	}
	return out, true, nil
}

func standing(bit int) string {
	if bit == 0 {
		return ""
	}
	return clan.RoleNames(bit)[0]
}

// Count implements votes.Ledger.
func (r *Reader) Count(ctx context.Context) (int, error) {
	v, err := r.view(ctx, r.Votes, "proposal_count")
	return whole(v), err
}

// Proposal implements votes.Ledger.
func (r *Reader) Proposal(
	ctx context.Context, id int,
) (votes.Proposal, error) {
	v, err := r.view(ctx, r.Votes, "proposal", scv.U32(id))
	if err != nil {
		if strings.Contains(err.Error(), "Error(Contract") {
			return votes.Proposal{}, votes.ErrNotFound
		}
		return votes.Proposal{}, err
	}
	s, err := r.view(ctx, r.Votes, "status", scv.U32(id))
	if err != nil {
		return votes.Proposal{}, err
	}
	m, _ := v.(map[string]any)
	if m == nil {
		return votes.Proposal{}, errors.New("not a proposal")
	}
	return proposal(id, m, variant(s)), nil
}

func proposal(id int, m map[string]any, status string) votes.Proposal {
	rule, _ := m["rule"].(map[string]any)
	p := votes.Proposal{
		ID: id, Kind: text(m["kind"]), Fingerprint: text(m["fingerprint"]),
		Proposer: text(m["proposer"]), Subject: text(m["subject"]),
		Opens: int64(whole(m["opens"])), Made: int64(whole(m["made"])),
		Ends:       int64(whole(m["ends"])),
		RevealEnds: int64(whole(m["reveal_ends"])),
		Rule: votes.Rule{Threshold: threshold(variant(rule["threshold"])),
			QuorumPct:  whole(rule["quorum_pct"]),
			MinMembers: whole(rule["min_members"])},
		Total: whole(m["total"]), Heads: whole(m["heads"]),
		Status: votes.Status(strings.ToLower(status)),
		Scores: []int64{}, TakingPart: whole(m["taking_part"]),
		Revealed: whole(m["revealed"]), Order: []int{}, Settled: []int{},
		Passed: m["passed"] == true, Used: m["used"] == true,
		HasOrder: m["done"] == true,
	}
	for _, x := range list(m["options"]) {
		p.Items = append(p.Items, text(x))
	}
	for _, x := range list(m["scores"]) {
		p.Scores = append(p.Scores, int64(whole(x)))
	}
	for _, x := range list(m["order"]) {
		p.Order = append(p.Order, whole(x))
	}
	for _, x := range list(m["settled"]) {
		p.Settled = append(p.Settled, whole(x))
	}
	return p
}

// threshold turns the contract's name into the API's.
func threshold(name string) string {
	for api, c := range Thresholds {
		if c == name {
			return api
		}
	}
	return strings.ToLower(name)
}

// Ballot implements votes.Ledger.
func (r *Reader) Ballot(
	ctx context.Context, id int, who string,
) (string, bool, error) {
	a, err := scv.Addr(who)
	if err != nil {
		return "", false, err
	}
	v, err := r.view(ctx, r.Votes, "ballot_of", scv.U32(id), a)
	if err != nil || v == nil {
		return "", false, err
	}
	return text(v), true, nil
}

// variant is the name of a unit variant of an enum, which the ledger gives
// as a list of one name.
func variant(v any) string {
	if l, ok := v.([]any); ok && len(l) > 0 {
		return text(l[0])
	}
	return text(v)
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func whole(v any) int {
	n, _ := v.(int64)
	return int(n)
}
