package fake

import (
	"context"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/votes/modules/client/votes"
)

func fp(b byte) string {
	return hex.EncodeToString(slices.Repeat([]byte{b}, 32))
}

type ballotOf struct {
	who     int
	amounts []int32
}

// run opens a proposal as member 0, has everyone commit and reveal, and
// counts it.
func run(
	t *testing.T, c *Chain, kind string, items int, ballots []ballotOf,
) votes.Proposal {
	t.Helper()
	c.Advance(10)
	list := make([]string, items)
	for i := range list {
		list[i] = fp(byte(i + 1))
	}
	id, err := openNow(c, kind, list)
	if err != nil {
		t.Fatal(err)
	}
	salt := func(who int) [32]byte {
		var s [32]byte
		s[0] = byte(who)
		return s
	}
	for _, b := range ballots {
		h, _ := votes.BallotHash(uint32(id), Address(byte(b.who)), b.amounts,
			salt(b.who))
		if err := c.commit(Address(byte(b.who)), id,
			hex.EncodeToString(h[:])); err != nil {
			t.Fatal(err)
		}
	}
	c.Advance(c.window)
	for _, b := range ballots {
		s := salt(b.who)
		if err := c.revealBallot(Address(byte(b.who)), id, b.amounts,
			hex.EncodeToString(s[:])); err != nil {
			t.Fatal(err)
		}
	}
	c.Advance(c.reveal)
	if err := c.finish(id); err != nil {
		t.Fatal(err)
	}
	p, err := c.Proposal(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func clanOf(t *testing.T, n int) *Chain {
	t.Helper()
	var who []string
	for i := 1; i <= n; i++ {
		who = append(who, Address(byte(i)))
	}
	c, err := New("C1", "C2", who[:3])
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range who[3:] {
		c.join(w, who[0])
	}
	return c
}

func same(a, b []int) bool { return slices.Equal(a, b) }

func TestAgainstCancelsFor(t *testing.T) {
	c := clanOf(t, 5)
	p := run(t, c, "rule", 1, []ballotOf{
		{1, []int32{100}}, {2, []int32{100}}, {3, []int32{100}},
		{4, []int32{-100}}, {5, []int32{-100}}})
	if p.Passed || p.Scores[0] != 100 {
		t.Fatalf("%+v", p)
	}
}

func TestAWeightedFirstItemPassesAgainstTheWholeWeight(t *testing.T) {
	c := clanOf(t, 5)
	c.bonus = 2
	c.members[Address(1)].roles = 4 // weighs 3: 7 in all
	p := run(t, c, "rule", 1, []ballotOf{
		{1, []int32{300}}, {2, []int32{100}}, {3, []int32{100}},
		{4, []int32{-100}}, {5, nil}})
	if !p.Passed || p.Scores[0] != 400 || p.Total != 7 {
		t.Fatalf("%+v", p)
	}
}

func TestTheHeaviestMembersBreakATie(t *testing.T) {
	c := clanOf(t, 5)
	c.bonus = 1
	c.members[Address(1)].roles = 4 // weighs 2
	p := run(t, c, "order", 3, []ballotOf{
		{1, []int32{100, 0, -100}},
		{2, []int32{-50, 0, 50}}, {3, []int32{-50, 0, 50}}})
	if !same(p.Order, []int{0, 1, 2}) || !same(p.Settled, []int{0, 1, 1}) {
		t.Fatalf("%+v", p)
	}
}

func TestEqualWeightsFallToTheProposersList(t *testing.T) {
	c := clanOf(t, 5)
	p := run(t, c, "order", 3, []ballotOf{
		{1, []int32{50, 0, -50}}, {2, []int32{-50, 0, 50}},
		{3, nil}})
	if !same(p.Order, []int{0, 1, 2}) || !same(p.Settled, []int{0, 2, 2}) {
		t.Fatalf("%+v", p)
	}
}

func TestAnOrderKeepsRejectedItemsAtTheBottom(t *testing.T) {
	c := clanOf(t, 5)
	p := run(t, c, "order", 3, []ballotOf{
		{1, []int32{-50, 0, 50}}, {2, []int32{-50, 20, 30}},
		{3, []int32{-50, 0, 50}}})
	if !same(p.Order, []int{2, 1, 0}) || p.Scores[0] >= 0 || !p.Passed {
		t.Fatalf("%+v", p)
	}
}

func TestASmallClanNeedsEveryone(t *testing.T) {
	c := clanOf(t, 3)
	p := run(t, c, "rule", 1, []ballotOf{
		{1, []int32{100}}, {2, []int32{100}}})
	if p.Passed {
		t.Fatalf("two of three is not everyone: %+v", p)
	}
}

func TestSomeoneWhoJoinedLateCannotVote(t *testing.T) {
	c := clanOf(t, 4)
	c.Advance(10)
	id, err := openNow(c, "rule", []string{fp(1)})
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(5)
	c.join(Address(9), Address(1))
	if err := c.commit(Address(9), id, fp(2)); err == nil {
		t.Fatal("a member who joined after the opening may not vote")
	}
}

func TestOverBudgetAndWrongSaltAreRefused(t *testing.T) {
	c := clanOf(t, 5)
	c.Advance(10)
	id, _ := openNow(c, "rule", []string{fp(1)})
	var salt [32]byte
	h, _ := votes.BallotHash(uint32(id), Address(2), []int32{500}, salt)
	if err := c.commit(Address(2), id, hex.EncodeToString(h[:])); err != nil {
		t.Fatal(err)
	}
	c.Advance(c.window)
	s := hex.EncodeToString(salt[:])
	if err := c.revealBallot(Address(2), id, []int32{500}, s); err == nil {
		t.Fatal("a weight of 1 may not spend 500")
	}
	if err := c.revealBallot(Address(2), id, []int32{-500}, s); err == nil {
		t.Fatal("not what was committed")
	}
}

func TestTheClockMovesTheStatus(t *testing.T) {
	c := clanOf(t, 4)
	c.Advance(10)
	id, _ := openNow(c, "rule", []string{fp(1)})
	status := func() votes.Status {
		p, _ := c.Proposal(context.Background(), id)
		return p.Status
	}
	if status() != votes.Voting {
		t.Fatal("voting first")
	}
	c.Advance(c.window)
	if status() != votes.Revealing {
		t.Fatal("then revealing")
	}
	c.Advance(c.reveal)
	if status() != votes.Closed {
		t.Fatal("then closed")
	}
}

var _ api.Notices = (*Chain)(nil)
var _ api.Relayer = (*Chain)(nil)

// openNow proposes as member 1, opening now and lasting the window.
func openNow(c *Chain, kind string, items []string) (int, error) {
	return c.propose(
		Address(1), kind, fp(9), items, "", c.now, c.now+c.window)
}

func TestTheProposerChoosesTheTimes(t *testing.T) {
	c := clanOf(t, 4)
	c.Advance(1000)
	w := c.window
	one := []string{fp(1)}
	// a past opening is fine; the finish still lasts the window from now
	id, err := c.propose(Address(1), "rule", fp(9), one, "", 5, c.now+w)
	if err != nil || c.status(c.props[id]) != votes.Voting {
		t.Fatalf("past opening: %v", err)
	}
	// too short, or already past, is refused
	for _, ends := range []int64{c.now - 1, c.now + w - 1} {
		if _, err := c.propose(
			Address(1), "rule", fp(9), one, "", c.now, ends); err == nil {
			t.Fatalf("finish %d must be refused", ends)
		}
	}
	// a later opening is scheduled until its time
	later := c.now + 500
	id, err = c.propose(Address(1), "rule", fp(9), one, "", later, later+w)
	if err != nil || c.status(c.props[id]) != votes.Scheduled {
		t.Fatalf("later opening: %v", err)
	}
	c.Advance(500)
	if c.status(c.props[id]) != votes.Voting {
		t.Fatal("it opens at its time")
	}
}
