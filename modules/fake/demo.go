package fake

import (
	"encoding/hex"

	"github.com/interlinked-project/clan/modules/client/document"
	"github.com/interlinked-project/clan/modules/client/entry"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// Demo ids: the clan and its votes contract in the demo.
const (
	DemoClan  = "CDEMOCLAN"
	DemoVotes = "CDEMOVOTES"
	// DemoEntry is the CMS contract the demo clan names as its entry.
	DemoEntry = "CDEMOENTRY"
)

// DemoOperatorURL is where the demo operator listens.
const DemoOperatorURL = "http://127.0.0.1:8480"

// DemoOperator is the account of the demo operator.
func DemoOperator() string { return Address(9) }

// Secret is a ballot a demo member committed. A real device keeps its own;
// the demo shows them so a page can be tried end to end.
type Secret struct {
	Proposal int     `json:"proposal"`
	Account  string  `json:"account"`
	Amounts  []int32 `json:"amounts"`
	Salt     string  `json:"salt"`
}

// Demo is a clan of three founders (accounts 1 to 3) with proposals in
// every state, numbered in the order they were opened: 0 passed and carried
// out, 1 an order that was counted, 2 revealing, 3 voting. Account 4 is
// invited, 5 is a stranger.
func Demo() (*Chain, []Secret) {
	who := []string{Address(1), Address(2), Address(3)}
	c, _ := New(DemoClan, DemoVotes, who)
	var secrets []Secret
	c.Advance(10)
	// a charter with a part for everyone, one for members and one for
	// the agents, to try what each caller sees
	c.charter.Fingerprint = c.Document(1,
		document.Source{ID: "purpose", Visibility: document.Public,
			Title: "Purpose", Content: []byte("We keep a small clan.")},
		document.Source{ID: "fees", Visibility: document.Members,
			Title:   "Fees and shares",
			Content: []byte("The clan takes two percent.")},
		document.Source{ID: "agents", Visibility: "role:agent",
			Title: "Agent terms", Content: []byte("An agent gets three.")})
	c.SetEntry(DemoEntry, entry.Record{Name: "Demo clan",
		Info: c.charter.Fingerprint, Listed: true,
		Operators: []entry.Operator{
			{Account: DemoOperator(), URL: DemoOperatorURL}}})

	open := func(n int, kind, text string, items int) int {
		list := make([]string, items)
		for i := range list {
			list[i] = c.Text(text + " / item " + string(rune('A'+i)))
		}
		id, _ := c.propose(
			Address(byte(n)), kind, c.Text(text), list, "",
			c.now, c.now+c.window,
		)
		return id
	}
	vote := func(id int, member int, amounts []int32) {
		var salt [32]byte
		salt[0], salt[1] = byte(member), byte(id)
		a := Address(byte(member))
		h, _ := votes.BallotHash(uint32(id), a, amounts, salt)
		_ = c.commit(a, id, hex.EncodeToString(h[:]))
		secrets = append(secrets, Secret{id, a, amounts,
			hex.EncodeToString(salt[:])})
	}
	show := func(id int, member int) {
		for _, s := range secrets {
			if s.Proposal == id && s.Account == Address(byte(member)) {
				_ = c.revealBallot(s.Account, id, s.Amounts, s.Salt)
			}
		}
	}

	// 2 and 3: counted before the others open
	p2 := open(1, "rule", "Give account 2 the operator role", 1)
	p3 := open(1, "order", "Which task first: A, B or C?", 3)
	for m := 1; m <= 3; m++ {
		vote(p2, m, []int32{100})
	}
	vote(p3, 1, []int32{50, 0, -50})
	vote(p3, 2, []int32{20, 30, -50})
	vote(p3, 3, []int32{-50, 0, 50})
	c.Advance(c.window)
	for m := 1; m <= 3; m++ {
		show(p2, m)
		show(p3, m)
	}
	c.Advance(c.reveal)
	_ = c.finish(p2)
	_ = c.finish(p3)
	_ = c.applyAction(p2, api.Action{
		Type: "grant_role", Role: "operator", Who: who[1]})

	// 1: opened now, revealing after the window
	p1 := open(2, "heavy", "A new charter, version 2", 1)
	for m := 1; m <= 3; m++ {
		vote(p1, m, []int32{100})
	}
	c.Advance(c.window)
	show(p1, 1)

	// 0: open now, two ballots committed
	p0 := open(3, "order", "Which task second: D, E or F?", 3)
	vote(p0, 1, []int32{50, 0, -50})
	vote(p0, 3, []int32{0, 50, -50})

	_ = c.invite(Address(1), Address(4))
	return c, secrets
}
