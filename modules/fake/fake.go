// Package fake is a clan and its votes in memory, with a clock that can be
// moved. It follows the contracts' rules so a page can be built and tried
// against the API without a network. It is NOT the contract: it checks no
// signatures and does not compare an applied action with the fingerprint
// members voted on.
package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/document"
	"github.com/interlinked-project/clan/modules/client/entry"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// maxWeight is the most a role may weigh.
const maxWeight = 100

type member struct {
	sponsor string
	since   int64
	roles   int
	// standing is the role bit a decision gave the member, 0 for none.
	standing int
	charter  int
}

type invite struct {
	sponsor string
	at      int64
}

type ballot struct {
	hash     string
	weight   int
	revealed bool
	amounts  []int32
}

type prop struct {
	votes.Proposal
	ballots   map[string]*ballot
	sealed    []string // who committed, in the order they first did
	topWeight int
	topScores []int64
	epoch     int
}

// Chain is the clan, its votes and the events they announced.
type Chain struct {
	mu      sync.Mutex
	now     int64
	ClanID  string
	VotesID string
	charter clan.Charter
	weights map[int]int // role bit -> weight, 1 until set
	order   []string
	members map[string]*member
	invites map[string]invite
	open    map[string]int
	props   []*prop
	rules   map[string]votes.Rule
	small   int
	window  int64
	reveal  int64
	epoch   int
	events  []api.Notice
	texts   map[string][]byte
	// the entry record: the CMS contract the clan names (none until a
	// decision does), and what that contract says
	entryCMS  string
	entryInfo entry.Record
}

// New is a clan of the given founders (three at least).
func New(clanID, votesID string, founders []string) (*Chain, error) {
	if len(founders) < 3 {
		return nil, errors.New("a clan needs at least three founders")
	}
	c := &Chain{
		now: 1_000, ClanID: clanID, VotesID: votesID,
		members: map[string]*member{}, invites: map[string]invite{},
		open: map[string]int{}, weights: map[int]int{},
		texts: map[string][]byte{},
		small: 5, window: 3 * 24 * 3600, reveal: 24 * 3600,
		rules: map[string]votes.Rule{
			"rule":  {Threshold: "majority", QuorumPct: 50, MinMembers: 2},
			"heavy": {Threshold: "two_thirds", QuorumPct: 60, MinMembers: 3},
			"order": {Threshold: "order", QuorumPct: 50, MinMembers: 2},
		},
	}
	c.charter = clan.Charter{Version: 1, Fingerprint: c.Text("The charter.")}
	for _, f := range founders {
		if _, dup := c.members[f]; dup {
			return nil, errors.New("a founder twice")
		}
		c.join(f, f)
	}
	return c, nil
}

// Document puts a document in storage (the skeleton and each section)
// and returns its fingerprint, the one the contract would hold.
func (c *Chain) Document(
	version int, sections ...document.Source,
) string {
	fp, files, err := document.Build(version, sections)
	if err != nil {
		panic(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, b := range files {
		c.texts[name] = b
	}
	return fp
}

// Text puts a text in storage and returns its fingerprint.
func (c *Chain) Text(s string) string {
	sum := sha256.Sum256([]byte(s))
	h := hex.EncodeToString(sum[:])
	c.texts[h] = []byte(s)
	return h
}

// Now is the clock, in seconds.
func (c *Chain) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock.
func (c *Chain) Advance(seconds int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += seconds
}

func (c *Chain) emit(kind string, data map[string]any) {
	c.events = append(c.events, api.Notice{
		Cursor: strconv.Itoa(len(c.events) + 1),
		Type:   kind, At: c.now, Data: data,
	})
}

func (c *Chain) join(who, sponsor string) {
	c.members[who] = &member{
		sponsor: sponsor, since: c.now, charter: c.charter.Version}
	c.order = append(c.order, who)
	c.emit("joined", map[string]any{"member": who, "sponsor": sponsor})
}

func (c *Chain) roleWeight(bit int) int {
	if w, ok := c.weights[bit]; ok {
		return w
	}
	return 1
}

// weightOf is what the role the clan gave the member weighs; 1 with none.
// A role a member declares never adds weight.
func (c *Chain) weightOf(m *member) int {
	if m.standing != 0 {
		return c.roleWeight(m.standing)
	}
	return 1
}

func (c *Chain) total() int {
	t := 0
	for _, m := range c.members {
		t += c.weightOf(m)
	}
	return t
}

func standingName(bit int) string {
	if bit == 0 {
		return ""
	}
	return clan.RoleNames(bit)[0]
}

// SetEntry makes the clan name a CMS contract and what it says about the
// clan, as a decision of the clan would.
func (c *Chain) SetEntry(cms string, r entry.Record) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entryCMS, c.entryInfo = cms, r
}

// Entry implements entry.Source. The second value is false until the clan
// has named an entry.
func (c *Chain) Entry(context.Context) (entry.Record, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entryCMS == "" {
		return entry.Record{}, false, nil
	}
	r := c.entryInfo
	r.CMS, r.Votes = c.entryCMS, c.VotesID
	return r, true, nil
}

// Info implements clan.Ledger.
func (c *Chain) Info(context.Context) (clan.Info, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return clan.Info{
		Charter: c.charter, Members: len(c.members),
		TotalWeight: c.total(), Votes: c.VotesID,
	}, nil
}

// Member implements clan.Ledger.
func (c *Chain) Member(
	_ context.Context, who string,
) (clan.Member, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.members[who]
	if !ok {
		return clan.Member{}, false, nil
	}
	return clan.Member{
		Account: who, Sponsor: m.sponsor, Since: m.since,
		Roles: clan.RoleNames(m.roles), Standing: standingName(m.standing),
		Weight: c.weightOf(m), Charter: m.charter,
	}, true, nil
}

// Members implements clan.Ledger.
func (c *Chain) Members(context.Context) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.order...), nil
}

// Get implements votes.Text.
func (c *Chain) Get(_ context.Context, fp string) ([]byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.texts[fp]
	return b, ok, nil
}

// Put keeps a text, as Store would. Only the demo and the tests write.
func (c *Chain) Put(_ context.Context, b []byte) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sum := sha256.Sum256(b)
	h := hex.EncodeToString(sum[:])
	c.texts[h] = append([]byte{}, b...)
	return h, nil
}

// Ballots implements votes.Ledger.
func (c *Chain) Ballots(
	_ context.Context, id int,
) ([]votes.BallotInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id < 0 || id >= len(c.props) {
		return nil, votes.ErrNotFound
	}
	p := c.props[id]
	list := []votes.BallotInfo{}
	for _, who := range p.sealed {
		b := p.ballots[who]
		info := votes.BallotInfo{Account: who, Hash: b.hash}
		if b.revealed {
			info.Revealed = true
			info.Amounts = append([]int32{}, b.amounts...)
		}
		list = append(list, info)
	}
	return list, nil
}

// Invitations implements clan.Ledger.
func (c *Chain) Invitations(context.Context) ([]clan.Invitation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := []clan.Invitation{}
	for who, i := range c.invites {
		list = append(list, clan.Invitation{
			Invitee: who, Sponsor: i.sponsor, At: i.at,
		})
	}
	sort.Slice(list, func(a, b int) bool {
		if list[a].At != list[b].At {
			return list[a].At < list[b].At
		}
		return list[a].Invitee < list[b].Invitee
	})
	return list, nil
}

// Since implements api.Notices.
func (c *Chain) Since(
	_ context.Context, cursor string, limit int,
) ([]api.Notice, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	from, _ := strconv.Atoi(cursor)
	if from < 0 || from > len(c.events) {
		from = 0
	}
	to := min(len(c.events), from+limit)
	return append([]api.Notice{}, c.events[from:to]...), strconv.Itoa(to), nil
}

// Count implements votes.Ledger.
func (c *Chain) Count(context.Context) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.props), nil
}

func (c *Chain) status(p *prop) votes.Status {
	switch {
	case p.Used:
		return votes.Used
	case p.HasOrder && p.Passed:
		return votes.Passed
	case p.HasOrder:
		return votes.Failed
	case c.now < p.Opens:
		return votes.Scheduled
	case c.now < p.Ends:
		return votes.Voting
	case c.now < p.RevealEnds:
		return votes.Revealing
	}
	return votes.Closed
}

// Proposal implements votes.Ledger.
func (c *Chain) Proposal(_ context.Context, id int) (votes.Proposal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id < 0 || id >= len(c.props) {
		return votes.Proposal{}, votes.ErrNotFound
	}
	p := c.props[id].Proposal
	p.Status = c.status(c.props[id])
	return p, nil
}

// Ballot implements votes.Ledger.
func (c *Chain) Ballot(
	_ context.Context, id int, who string,
) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id < 0 || id >= len(c.props) {
		return "", false, votes.ErrNotFound
	}
	b, ok := c.props[id].ballots[who]
	if !ok {
		return "", false, nil
	}
	return b.hash, true, nil
}

// Relay implements api.Relayer: it does what the signed call says. The
// signature is not checked.
func (c *Chain) Relay(_ context.Context, s api.Signed) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.do(s.Account, s.Call); err != nil {
		return "", err
	}
	raw, _ := json.Marshal(s)
	sum := sha256.Sum256(append(raw, byte(len(c.events))))
	return hex.EncodeToString(sum[:]), nil
}

// Do runs a call as an account, as a relayed one would.
func (c *Chain) Do(account string, call api.Call) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.do(account, call)
}

func (c *Chain) do(account string, call api.Call) error {
	raw, _ := json.Marshal(call.Args)
	var args []json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil || len(args) == 0 {
		return errors.New("no arguments")
	}
	at := func(i int, into any) error {
		if i >= len(args) {
			return fmt.Errorf("argument %d is missing", i)
		}
		return json.Unmarshal(args[i], into)
	}
	var who string
	if err := at(0, &who); err != nil || who != account {
		return errors.New("the first argument must be the signer")
	}
	switch call.Function {
	case "invite", "withdraw":
		var other string
		if err := at(1, &other); err != nil {
			return err
		}
		if call.Function == "invite" {
			return c.invite(who, other)
		}
		return c.withdraw(who, other)
	case "accept":
		var v int
		if err := at(1, &v); err != nil {
			return err
		}
		return c.accept(who, v)
	case "leave":
		return c.leave(who, false)
	case "declare", "drop_role":
		var role string
		if err := at(1, &role); err != nil {
			return err
		}
		return c.role(who, call.Function == "declare", role)
	case "propose":
		var p struct {
			kind, fp, subject string
			items             []string
			opens, ends       int64
		}
		if err := errors.Join(at(1, &p.kind), at(2, &p.fp), at(3, &p.items),
			at(4, &p.subject), at(5, &p.opens), at(6, &p.ends)); err != nil {
			return err
		}
		_, err := c.propose(
			who, p.kind, p.fp, p.items, p.subject, p.opens, p.ends)
		return err
	case "commit":
		var id int
		var h string
		if err := errors.Join(at(1, &id), at(2, &h)); err != nil {
			return err
		}
		return c.commit(who, id, h)
	case "reveal":
		var id int
		var amounts []int32
		var salt string
		if err := errors.Join(at(1, &id), at(2, &amounts),
			at(3, &salt)); err != nil {
			return err
		}
		return c.revealBallot(who, id, amounts, salt)
	case "finish":
		var id int
		if err := at(1, &id); err != nil {
			return err
		}
		return c.finish(id)
	case "apply":
		var id int
		var a api.Action
		if err := errors.Join(at(1, &id), at(2, &a)); err != nil {
			return err
		}
		return c.applyAction(id, a)
	}
	return fmt.Errorf("no such function: %s", call.Function)
}
