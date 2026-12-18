package chain

import (
	"context"
	"errors"
	"fmt"

	"github.com/interlinked-project/clan/modules/client/clan"
)

// Source is what Verify asks the ledger. A Reader is one.
type Source interface {
	Info(ctx context.Context) (clan.Info, error)
	Member(ctx context.Context, who string) (clan.Member, bool, error)
	Count(ctx context.Context) (int, error)
	Ballot(ctx context.Context, id int, who string) (string, bool, error)
}

var _ Source = (*Reader)(nil)

// Verify compares a copy with what the contracts say now. The ledger can
// answer questions about one account or one ballot; it cannot list them, so
// this proves a copy right where it can be asked, and not where it cannot:
//
//   - the number of members is the contract's, and each one in the copy is
//     a member there;
//   - each ballot in the copy has the fingerprint the contract holds for it,
//     and every member's ballot the contract holds is in the copy.
//
// Invitations and notices cannot be asked of the contract; for them only
// the agreement of several operators (see Adopt) is a check.
func Verify(ctx context.Context, c *Copy, r Source) error {
	var bad []error
	note := func(f string, a ...any) {
		if len(bad) < 10 {
			bad = append(bad, fmt.Errorf(f, a...))
		}
	}
	members, err := c.Members(ctx)
	if err != nil {
		return err
	}
	info, err := r.Info(ctx)
	if err != nil {
		return err
	}
	if info.Members != len(members) {
		note("the contract has %d members, the copy %d", info.Members,
			len(members))
	}
	in := map[string]bool{}
	for _, who := range members {
		in[who] = true
		if _, ok, err := r.Member(ctx, who); err != nil {
			return err
		} else if !ok {
			note("%s is in the copy and not a member", who)
		}
	}
	count, err := r.Count(ctx)
	if err != nil {
		return err
	}
	for id := 0; id < count; id++ {
		list, err := c.Ballots(ctx, id)
		if err != nil {
			return err
		}
		sealed := map[string]string{}
		for _, b := range list {
			sealed[b.Account] = b.Hash
			h, ok, err := r.Ballot(ctx, id, b.Account)
			if err != nil {
				return err
			}
			// a member who left no longer has a ballot there
			if ok && h != b.Hash || !ok && in[b.Account] {
				note("proposal %d: the ballot of %s differs", id,
					b.Account)
			}
		}
		for _, who := range members {
			h, ok, err := r.Ballot(ctx, id, who)
			if err != nil {
				return err
			}
			if ok && sealed[who] != h {
				note("proposal %d: the ballot of %s is missing", id, who)
			}
		}
	}
	return errors.Join(bad...)
}
