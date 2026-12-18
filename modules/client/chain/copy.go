package chain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// Copy is what the two contracts' events add up to: who the members are,
// which invitations are open, which ballots were sealed and shown, and the
// notices. The contracts keep none of these as lists. The copy starts at
// the ledger where the contracts were made and must never skip one: the
// public RPC keeps events for about seven days, so an operator that stops
// for longer cannot rebuild it from the chain and must take a copy from
// another operator.
type Copy struct {
	mu    sync.Mutex
	path  string
	state state
}

type invite struct {
	Sponsor string `json:"sponsor"`
	At      int64  `json:"at"`
}

type ballot struct {
	Account  string  `json:"account"`
	Hash     string  `json:"hash"`
	Revealed bool    `json:"revealed"`
	Amounts  []int32 `json:"amounts"`
}

// state is what is kept in the file.
type state struct {
	Clan    string            `json:"clan"`
	Votes   string            `json:"votes"`
	Start   int64             `json:"start_ledger"`
	Cursor  string            `json:"cursor"`
	Ledger  int64             `json:"ledger"` // the last one read
	Members []string          `json:"members"`
	Invites map[string]invite `json:"invitations"`
	Ballots map[int][]*ballot `json:"ballots"`
	Notices []api.Notice      `json:"notices"`
}

// NewCopy starts a copy at the ledger the contracts were made in. If the
// file exists it is read and the contracts must match.
func NewCopy(path, clanID, votesID string, start int64) (*Copy, error) {
	c := &Copy{path: path, state: state{
		Clan: clanID, Votes: votesID, Start: start,
		Invites: map[string]invite{}, Ballots: map[int][]*ballot{}}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	var s state
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("the copy is damaged: %w", err)
	}
	if s.Clan != clanID || s.Votes != votesID {
		return nil, errors.New("the copy is of other contracts")
	}
	if s.Invites == nil {
		s.Invites = map[string]invite{}
	}
	if s.Ballots == nil {
		s.Ballots = map[int][]*ballot{}
	}
	c.state = s
	return c, nil
}

// Save writes the copy to its file. It writes a new file and moves it into
// place, so a stop in the middle leaves the old copy whole.
func (c *Copy) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.save()
}

func (c *Copy) save() error {
	raw, err := json.Marshal(c.state)
	if err != nil {
		return err
	}
	tmp := c.path + ".new"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

// Poll reads the events there are and saves. It returns how many it took
// in. A server that no longer has the events the copy needs gives an error
// that wraps rpc.ErrTooOld; the copy is then left as it was.
func (c *Copy) Poll(ctx context.Context, r *rpc.Client) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for {
		next := c.state.Ledger
		if c.state.Cursor == "" {
			next = c.state.Start
		}
		page, err := r.Events(ctx, []string{c.state.Clan, c.state.Votes},
			next, c.state.Cursor, 100)
		if err != nil {
			return total, err
		}
		for _, e := range page.Events {
			if err := c.apply(e); err != nil {
				return total, err
			}
			total++
		}
		if page.Cursor != "" {
			c.state.Cursor = page.Cursor
		}
		if page.LatestLedger > c.state.Ledger {
			c.state.Ledger = page.LatestLedger
		}
		if len(page.Events) < 100 {
			return total, c.save()
		}
	}
}

// Apply takes in one event. Events must come in the order of the ledger.
func (c *Copy) Apply(e rpc.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.apply(e)
}

func (c *Copy) apply(e rpc.Event) error {
	if !e.Successful {
		return nil // an event of a call that was undone
	}
	at := closed(e.LedgerClosed)
	s := &c.state
	note := func(kind string, data map[string]any) {
		s.Notices = append(s.Notices, api.Notice{
			Cursor: strconv.Itoa(len(s.Notices) + 1), Type: kind, At: at,
			Data: data})
	}
	switch e.ContractID {
	case s.Clan:
		ev, err := clan.DecodeEvent(e.Topic, e.Value)
		if errors.Is(err, clan.ErrNotOurs) {
			return nil
		}
		if err != nil {
			return err
		}
		c.clanEvent(ev, at, note)
	case s.Votes:
		ev, err := votes.DecodeEvent(e.Topic, e.Value)
		if errors.Is(err, votes.ErrNotOurs) {
			return nil
		}
		if err != nil {
			return err
		}
		c.votesEvent(ev, note)
	}
	return nil
}

func (c *Copy) clanEvent(
	ev clan.Event, at int64, note func(string, map[string]any),
) {
	s := &c.state
	switch ev.Kind {
	case "joined":
		if !has(s.Members, ev.Member) {
			s.Members = append(s.Members, ev.Member)
		}
		delete(s.Invites, ev.Member)
		note("joined", map[string]any{"member": ev.Member,
			"sponsor": ev.Sponsor})
	case "left":
		s.Members = without(s.Members, ev.Member)
		note("left", map[string]any{"member": ev.Member,
			"removed": ev.Removed})
	case "invited":
		s.Invites[ev.Invitee] = invite{ev.Sponsor, at}
		note("invited", map[string]any{"invitee": ev.Invitee,
			"sponsor": ev.Sponsor})
	case "withdrawn":
		delete(s.Invites, ev.Invitee)
		note("withdrawn", map[string]any{"invitee": ev.Invitee})
	case "roles":
		note("roles", map[string]any{"member": ev.Member,
			"roles": clan.RoleNames(ev.Roles)})
	case "charter":
		note("charter_changed", map[string]any{
			"version": ev.Version, "fingerprint": ev.Fingerprint})
	case "applied":
		note("applied", map[string]any{"id": ev.ID})
	}
}

func (c *Copy) votesEvent(ev votes.Event, note func(string, map[string]any)) {
	switch ev.Kind {
	case "proposed":
		note("vote_opened", map[string]any{
			"id": ev.ID, "kind": ev.ProposalOf, "opens": ev.Opens,
			"ends": ev.Ends, "reveal_ends": ev.RevealEnds})
	case "committed":
		b := c.ballotOf(ev.ID, ev.Member)
		b.Hash, b.Revealed, b.Amounts = ev.Hash, false, nil
	case "revealed":
		b := c.ballotOf(ev.ID, ev.Member)
		b.Revealed, b.Amounts = true, ev.Amounts
	case "counted":
		note("vote_counted", map[string]any{"id": ev.ID,
			"passed": ev.Passed})
	}
}

func (c *Copy) ballotOf(id int, who string) *ballot {
	for _, b := range c.state.Ballots[id] {
		if b.Account == who {
			return b
		}
	}
	b := &ballot{Account: who}
	c.state.Ballots[id] = append(c.state.Ballots[id], b)
	return b
}

func closed(t string) int64 {
	p, err := time.Parse(time.RFC3339, t)
	if err != nil {
		return 0
	}
	return p.Unix()
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func without(l []string, s string) []string {
	out := make([]string, 0, len(l))
	for _, x := range l {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

// Members implements clan.Ledger's list: the members, in the order they
// joined.
func (c *Copy) Members(context.Context) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.state.Members...), nil
}

// Invitations lists the invitations that are open.
func (c *Copy) Invitations(context.Context) ([]clan.Invitation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []clan.Invitation{}
	for who, i := range c.state.Invites {
		out = append(out, clan.Invitation{
			Invitee: who, Sponsor: i.Sponsor, At: i.At})
	}
	sort.Slice(out, func(a, b int) bool {
		return out[a].Invitee < out[b].Invitee
	})
	return out, nil
}

// Ballots lists who sealed a ballot on a proposal, and what those who
// showed theirs gave.
func (c *Copy) Ballots(
	_ context.Context, id int,
) ([]votes.BallotInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []votes.BallotInfo{}
	for _, b := range c.state.Ballots[id] {
		out = append(out, votes.BallotInfo{Account: b.Account,
			Hash: b.Hash, Revealed: b.Revealed, Amounts: b.Amounts})
	}
	return out, nil
}

// Since implements api.Notices.
func (c *Copy) Since(
	_ context.Context, cursor string, limit int,
) ([]api.Notice, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.state.Notices
	from, _ := strconv.Atoi(cursor)
	if from < 0 || from > len(n) {
		from = 0
	}
	to := min(len(n), from+limit)
	return append([]api.Notice{}, n[from:to]...), strconv.Itoa(to), nil
}

// Chain is the reader and the copy together: the ledgers the API wants.
type Chain struct {
	*Reader
	*Copy
}
