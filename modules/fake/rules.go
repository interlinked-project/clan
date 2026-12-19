package fake

import (
	"encoding/hex"
	"errors"
	"slices"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

const maxInvites = 2

func (c *Chain) invite(sponsor, invitee string) error {
	if _, ok := c.members[sponsor]; !ok {
		return errors.New("not a member")
	}
	if _, ok := c.members[invitee]; ok {
		return errors.New("already a member")
	}
	if _, ok := c.invites[invitee]; ok {
		return errors.New("an invitation is open already")
	}
	if c.open[sponsor] >= maxInvites {
		return errors.New("two invitations are open already")
	}
	c.open[sponsor]++
	c.invites[invitee] = invite{sponsor, c.now}
	c.emit("invited", map[string]any{"invitee": invitee, "sponsor": sponsor})
	return nil
}

func (c *Chain) withdraw(sponsor, invitee string) error {
	i, ok := c.invites[invitee]
	if !ok || i.sponsor != sponsor {
		return errors.New("no such invitation")
	}
	delete(c.invites, invitee)
	c.open[sponsor]--
	c.emit("withdrawn", map[string]any{"invitee": invitee})
	return nil
}

func (c *Chain) accept(invitee string, version int) error {
	if _, ok := c.members[invitee]; ok {
		return errors.New("already a member")
	}
	i, ok := c.invites[invitee]
	if !ok {
		return errors.New("no invitation")
	}
	if version != c.charter.Version {
		return errors.New("not the current charter version")
	}
	if _, ok := c.members[i.sponsor]; !ok {
		return errors.New("the sponsor is no longer a member")
	}
	delete(c.invites, invitee)
	c.open[i.sponsor]--
	c.join(invitee, i.sponsor)
	return nil
}

func (c *Chain) leave(who string, removed bool) error {
	if _, ok := c.members[who]; !ok {
		return errors.New("not a member")
	}
	delete(c.members, who)
	c.order = slices.DeleteFunc(c.order, func(a string) bool {
		return a == who
	})
	c.emit("left", map[string]any{"member": who, "removed": removed})
	return nil
}

func (c *Chain) role(who string, add bool, role string) error {
	m, ok := c.members[who]
	if !ok {
		return errors.New("not a member")
	}
	bit := map[string]int{
		clan.Partner: clan.PartnerBit, clan.Agent: clan.AgentBit,
		clan.Operator: clan.OperatorBit,
	}[role]
	if bit == 0 || (add && bit == clan.OperatorBit) {
		return errors.New("bad role")
	}
	if add {
		m.roles |= bit
	} else {
		m.roles &^= bit
		if m.standing == bit { // giving up the role gives up its weight
			m.standing = 0
		}
	}
	c.emit("roles", map[string]any{
		"member": who, "roles": clan.RoleNames(m.roles)})
	return nil
}

func (c *Chain) propose(
	who, kind, fp string, items []string, subject string,
	opens, ends int64,
) (int, error) {
	if _, ok := c.members[who]; !ok {
		return 0, errors.New("not a member")
	}
	if len(items) < 1 || len(items) > 16 {
		return 0, errors.New("one to sixteen items")
	}
	rule, ok := c.rules[kind]
	if !ok {
		return 0, errors.New("no rule for this kind")
	}
	if len(c.members) < c.small {
		if rule.Threshold != "order" {
			rule.Threshold = "all"
		}
		rule.QuorumPct = 100
	}
	if ends < max(opens, c.now)+c.window {
		return 0, errors.New("voting must last at least the window")
	}
	total, heads := c.total(), len(c.members)
	if m, ok := c.members[subject]; ok && subject != "" {
		total -= c.weightOf(m)
		heads--
	}
	if total == 0 || heads == 0 {
		return 0, errors.New("nobody could vote")
	}
	id := len(c.props)
	p := &prop{ballots: map[string]*ballot{}, epoch: c.epoch,
		topScores: make([]int64, len(items))}
	p.Proposal = votes.Proposal{
		ID: id, Kind: kind, Fingerprint: fp, Items: items, Proposer: who,
		Subject: subject, Opens: opens, Made: c.now, Ends: ends,
		RevealEnds: ends + c.reveal, Rule: rule,
		Total: total, Heads: heads, Scores: make([]int64, len(items)),
		Order: []int{}, Settled: []int{},
	}
	c.props = append(c.props, p)
	c.emit("vote_opened", map[string]any{
		"id": id, "kind": kind, "proposer": who,
		"ends": p.Ends, "reveal_ends": p.RevealEnds})
	return id, nil
}

func (c *Chain) proposal(id int) (*prop, error) {
	if id < 0 || id >= len(c.props) {
		return nil, votes.ErrNotFound
	}
	return c.props[id], nil
}

func (c *Chain) commit(who string, id int, hash string) error {
	m, ok := c.members[who]
	if !ok {
		return errors.New("not a member")
	}
	p, err := c.proposal(id)
	if err != nil {
		return err
	}
	switch {
	case c.status(p) != votes.Voting:
		return errors.New("not the time to commit")
	case p.Subject == who:
		return errors.New("you may not vote on a decision about yourself")
	case m.since+1 > p.Made:
		return errors.New("you joined after this proposal opened")
	case c.epoch != p.epoch:
		return errors.New("a weight was raised after this proposal opened")
	}
	b, ok := p.ballots[who]
	if !ok {
		b = &ballot{weight: c.weightOf(m)}
		p.ballots[who] = b
		p.sealed = append(p.sealed, who)
	}
	b.hash = hash
	return nil
}

func (c *Chain) revealBallot(
	who string, id int, amounts []int32, saltHex string,
) error {
	if _, ok := c.members[who]; !ok {
		return errors.New("not a member")
	}
	p, err := c.proposal(id)
	if err != nil {
		return err
	}
	if c.status(p) != votes.Revealing {
		return errors.New("not the time to reveal")
	}
	b, ok := p.ballots[who]
	if !ok {
		return errors.New("no ballot committed")
	}
	if b.revealed {
		return errors.New("already revealed")
	}
	var salt [32]byte
	raw, err := hex.DecodeString(saltHex)
	if err != nil || len(raw) != 32 {
		return errors.New("bad salt")
	}
	copy(salt[:], raw)
	h, err := votes.BallotHash(uint32(id), who, amounts, salt)
	if err != nil || hex.EncodeToString(h[:]) != b.hash {
		return errors.New("not what was committed")
	}
	abstain := len(amounts) == 0
	if !abstain {
		if len(amounts) != len(p.Items) {
			return errors.New("one amount for each item")
		}
		if !votes.Within(amounts, b.weight) {
			return errors.New("more than your weight")
		}
	}
	b.revealed = true
	b.amounts = append([]int32{}, amounts...)
	if !abstain {
		switch {
		case b.weight > p.topWeight:
			p.topWeight = b.weight
			for i, a := range amounts {
				p.topScores[i] = int64(a)
			}
		case b.weight == p.topWeight:
			for i, a := range amounts {
				p.topScores[i] += int64(a)
			}
		}
		for i, a := range amounts {
			p.Scores[i] += int64(a)
		}
	}
	p.TakingPart += b.weight
	p.Revealed++
	return nil
}

func (c *Chain) finish(id int) error {
	p, err := c.proposal(id)
	if err != nil {
		return err
	}
	if p.HasOrder {
		return nil
	}
	if c.status(p) != votes.Closed {
		return errors.New("not the time to count")
	}
	arrange(p)
	enough := p.TakingPart*100 >= p.Total*p.Rule.QuorumPct &&
		p.Revealed >= p.Rule.MinMembers
	p.HasOrder = true
	if enough {
		first := p.Scores[p.Order[0]]
		p.Passed = p.Rule.Threshold == "order" ||
			(first > 0 && reaches(first, p.Total, p.Rule.Threshold))
	}
	c.emit("vote_counted", map[string]any{"id": id, "passed": p.Passed,
		"order": p.Order})
	return nil
}

func reaches(score int64, total int, threshold string) bool {
	whole := int64(total) * votes.Scale
	switch threshold {
	case "majority":
		return score*2 > whole
	case "two_thirds":
		return score*3 >= whole*2
	case "all":
		return score >= whole
	}
	return true
}

// above says whether item a is placed over item b, and by what: 0 score,
// 1 the heaviest members' amounts, 2 the proposer's list.
func above(p *prop, a, b int) (bool, int) {
	if p.Scores[a] != p.Scores[b] {
		return p.Scores[a] > p.Scores[b], 0
	}
	if p.topScores[a] != p.topScores[b] {
		return p.topScores[a] > p.topScores[b], 1
	}
	return a < b, 2
}

func arrange(p *prop) {
	order := []int{}
	for item := range p.Items {
		at := len(order)
		for at > 0 {
			if over, _ := above(p, item, order[at-1]); !over {
				break
			}
			at--
		}
		order = slices.Insert(order, at, item)
	}
	settled := []int{0}
	for i := 1; i < len(order); i++ {
		_, how := above(p, order[i-1], order[i])
		settled = append(settled, how)
	}
	p.Order, p.Settled = order, settled
}

// kindOf is the kind of decision an action must be voted on under.
func kindOf(a api.Action) string {
	if a.Type == "grant_role" && a.Role == clan.Operator {
		return "rule"
	}
	return "heavy"
}

func (c *Chain) applyAction(id int, a api.Action) error {
	p, err := c.proposal(id)
	if err != nil {
		return err
	}
	switch {
	case p.Kind != kindOf(a):
		return errors.New("voted on as another kind of decision")
	case p.Used:
		return errors.New("already carried out")
	case !p.Passed:
		return errors.New("the proposal has not passed")
	}
	if err := c.run(a); err != nil {
		return err
	}
	p.Used = true
	c.emit("applied", map[string]any{"id": id, "action": a.Type})
	return nil
}

// runRole gives a member the one role that carries weight, or takes it.
func (c *Chain) runRole(a api.Action) error {
	m, ok := c.members[a.Who]
	bit := clan.RoleBit(a.Role)
	switch {
	case !ok:
		return errors.New("not a member")
	case bit == 0:
		return errors.New("bad role")
	case a.Type == "grant_role" && m.standing != 0:
		return errors.New("the member holds a role that carries weight")
	case a.Type == "revoke_role" && m.standing != bit:
		return errors.New("the member does not hold that role")
	}
	if a.Type == "grant_role" {
		if c.roleWeight(bit) > 1 {
			c.epoch++
		}
		m.roles |= bit
		m.standing = bit
	} else {
		if bit == clan.OperatorBit { // the operator role exists by decision
			m.roles &^= bit
		}
		m.standing = 0
	}
	c.emit("roles", map[string]any{
		"member": a.Who, "roles": clan.RoleNames(m.roles)})
	return nil
}

func (c *Chain) run(a api.Action) error {
	switch a.Type {
	case "grant_role", "revoke_role":
		return c.runRole(a)
	case "remove":
		return c.leave(a.Who, true)
	case "set_role_weight":
		bit := clan.RoleBit(a.Role)
		if bit == 0 || a.Weight < 1 || a.Weight > maxWeight {
			return errors.New("bad role or weight")
		}
		if a.Weight > c.roleWeight(bit) {
			c.epoch++
		}
		c.weights[bit] = a.Weight
	case "set_rule":
		c.rules[a.Kind] = votes.Rule{Threshold: a.Threshold,
			QuorumPct: a.QuorumPct, MinMembers: a.MinMembers}
	case "charter":
		c.charter.Version++
		c.charter.Fingerprint = a.Fingerprint
		c.emit("charter_changed", map[string]any{
			"version": c.charter.Version, "fingerprint": a.Fingerprint})
	case "set_entry":
		if a.Entry == "" {
			return errors.New("a contract address is needed")
		}
		c.entryCMS = a.Entry
	default:
		return errors.New("no such action")
	}
	return nil
}
