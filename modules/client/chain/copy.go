package chain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
	_ "modernc.org/sqlite" // the driver; it needs no C compiler
)

// Copy is what the two contracts' events add up to: who the members are,
// which invitations are open, which ballots were sealed and shown, and the
// notices. The contracts keep none of these as lists. It lives in one
// SQLite file next to the operator, so reads are queries and a page of
// events and the place reached in them are written together or not at all.
//
// The copy starts at the ledger where the contracts were made and must never
// skip one: the public RPC keeps events for about seven days, so an
// operator that stops for longer cannot rebuild it from the chain and must
// take a copy from another operator.
type Copy struct {
	mu    sync.Mutex // one writer at a time
	db    *sql.DB
	clan  string
	votes string
	start int64
}

const schema = `
create table if not exists meta (k text primary key, v text not null);
create table if not exists members (
	seq integer primary key autoincrement, account text not null unique);
create table if not exists invites (
	invitee text primary key, sponsor text not null, at integer not null);
create table if not exists ballots (
	seq integer primary key autoincrement,
	proposal integer not null, account text not null,
	hash text not null default '', revealed integer not null default 0,
	amounts text, unique (proposal, account));
create table if not exists events (
	id text primary key, ledger integer not null, contract text not null,
	body text not null);
create table if not exists notices (
	id integer primary key autoincrement, type text not null,
	at integer not null, data text not null);`

// NewCopy opens the copy in the file, or makes it, to start at the ledger
// the contracts were made in. If the file exists its contracts must match.
func NewCopy(path, clanID, votesID string, start int64) (*Copy, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"+
		"&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	c := &Copy{db: db, clan: clanID, votes: votesID, start: start}
	if err := c.open(); err != nil {
		db.Close()
		return nil, err
	}
	return c, nil
}

func (c *Copy) open() error {
	if _, err := c.db.Exec(schema); err != nil {
		return fmt.Errorf("the copy is damaged: %w", err)
	}
	have := map[string]string{}
	rows, err := c.db.Query(`select k, v from meta`)
	if err != nil {
		return fmt.Errorf("the copy is damaged: %w", err)
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return err
		}
		have[k] = v
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(have) == 0 {
		for k, v := range map[string]string{"clan": c.clan,
			"votes": c.votes, "start": strconv.FormatInt(c.start, 10),
			"cursor": "", "ledger": "0"} {
			if _, err := c.db.Exec(
				`insert into meta (k, v) values (?, ?)`, k, v); err != nil {
				return err
			}
		}
		return nil
	}
	if have["clan"] != c.clan || have["votes"] != c.votes {
		return errors.New("the copy is of other contracts")
	}
	c.start, _ = strconv.ParseInt(have["start"], 10, 64)
	return nil
}

// Close closes the file.
func (c *Copy) Close() error { return c.db.Close() }

func (c *Copy) meta(tx *sql.Tx, k string) (string, error) {
	var v string
	err := tx.QueryRow(`select v from meta where k = ?`, k).Scan(&v)
	return v, err
}

func (c *Copy) setMeta(tx *sql.Tx, k, v string) error {
	_, err := tx.Exec(`update meta set v = ? where k = ?`, v, k)
	return err
}

// Poll reads the events there are and takes them in. It returns how many.
// Each page of events and the cursor after it are written in one step, so
// a stop in the middle leaves the copy whole at the last page. A server
// that no longer has the events the copy needs gives an error that wraps
// rpc.ErrTooOld; the copy is then left as it was.
func (c *Copy) Poll(ctx context.Context, r *rpc.Client) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for {
		var cursor, ledger string
		err := c.db.QueryRowContext(ctx,
			`select (select v from meta where k = 'cursor'),
			        (select v from meta where k = 'ledger')`).
			Scan(&cursor, &ledger)
		if err != nil {
			return total, err
		}
		next, _ := strconv.ParseInt(ledger, 10, 64)
		if cursor == "" {
			next = c.start
		}
		page, err := r.Events(ctx, []string{c.clan, c.votes}, next,
			cursor, 100)
		if err != nil {
			return total, err
		}
		err = c.write(ctx, func(tx *sql.Tx) error {
			for _, e := range page.Events {
				if err := c.apply(tx, e); err != nil {
					return err
				}
			}
			if page.Cursor != "" {
				if err := c.setMeta(tx, "cursor", page.Cursor); err != nil {
					return err
				}
			}
			if page.LatestLedger > next {
				return c.setMeta(tx, "ledger",
					strconv.FormatInt(page.LatestLedger, 10))
			}
			return nil
		})
		if err != nil {
			return total, err
		}
		total += len(page.Events)
		if len(page.Events) < 100 {
			return total, nil
		}
	}
}

func (c *Copy) write(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Apply takes in one event. Events must come in the order of the ledger.
func (c *Copy) Apply(e rpc.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.write(context.Background(), func(tx *sql.Tx) error {
		return c.apply(tx, e)
	})
}

func (c *Copy) apply(tx *sql.Tx, e rpc.Event) error {
	// Every event is kept as it came, so another operator can be given the
	// history. One that is already here is not taken in twice.
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	res, err := tx.Exec(`insert or ignore into events
		(id, ledger, contract, body) values (?, ?, ?, ?)`,
		e.ID, e.Ledger, e.ContractID, string(raw))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if !e.Successful {
		return nil // an event of a call that was undone
	}
	at := closed(e.LedgerClosed)
	switch e.ContractID {
	case c.clan:
		ev, err := clan.DecodeEvent(e.Topic, e.Value)
		if errors.Is(err, clan.ErrNotOurs) {
			return nil
		}
		if err != nil {
			return err
		}
		return clanEvent(tx, ev, at)
	case c.votes:
		ev, err := votes.DecodeEvent(e.Topic, e.Value)
		if errors.Is(err, votes.ErrNotOurs) {
			return nil
		}
		if err != nil {
			return err
		}
		return votesEvent(tx, ev, at)
	}
	return nil
}

func note(
	tx *sql.Tx, kind string, at int64, data map[string]any,
) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`insert into notices (type, at, data) values (?, ?, ?)`,
		kind, at, string(raw))
	return err
}

func clanEvent(tx *sql.Tx, ev clan.Event, at int64) error {
	var err error
	switch ev.Kind {
	case "joined":
		if _, err = tx.Exec(`insert or ignore into members (account)
			values (?)`, ev.Member); err != nil {
			return err
		}
		if _, err = tx.Exec(`delete from invites where invitee = ?`,
			ev.Member); err != nil {
			return err
		}
		return note(tx, "joined", at, map[string]any{"member": ev.Member,
			"sponsor": ev.Sponsor})
	case "left":
		if _, err = tx.Exec(`delete from members where account = ?`,
			ev.Member); err != nil {
			return err
		}
		return note(tx, "left", at, map[string]any{"member": ev.Member,
			"removed": ev.Removed})
	case "invited":
		if _, err = tx.Exec(`insert or replace into invites
			(invitee, sponsor, at) values (?, ?, ?)`, ev.Invitee,
			ev.Sponsor, at); err != nil {
			return err
		}
		return note(tx, "invited", at, map[string]any{
			"invitee": ev.Invitee, "sponsor": ev.Sponsor})
	case "withdrawn":
		if _, err = tx.Exec(`delete from invites where invitee = ?`,
			ev.Invitee); err != nil {
			return err
		}
		return note(tx, "withdrawn", at, map[string]any{
			"invitee": ev.Invitee})
	case "roles":
		return note(tx, "roles", at, map[string]any{"member": ev.Member,
			"roles": clan.RoleNames(ev.Roles)})
	case "charter":
		return note(tx, "charter_changed", at, map[string]any{
			"version": ev.Version, "fingerprint": ev.Fingerprint})
	case "applied":
		return note(tx, "applied", at, map[string]any{"id": ev.ID})
	}
	return nil
}

func votesEvent(tx *sql.Tx, ev votes.Event, at int64) error {
	switch ev.Kind {
	case "proposed":
		return note(tx, "vote_opened", at, map[string]any{
			"id": ev.ID, "kind": ev.ProposalOf, "opens": ev.Opens,
			"ends": ev.Ends, "reveal_ends": ev.RevealEnds})
	case "committed":
		_, err := tx.Exec(`insert into ballots
			(proposal, account, hash, revealed, amounts)
			values (?, ?, ?, 0, null)
			on conflict (proposal, account) do update set
			hash = excluded.hash, revealed = 0, amounts = null`,
			ev.ID, ev.Member, ev.Hash)
		return err
	case "revealed":
		raw, err := json.Marshal(ev.Amounts)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`insert into ballots
			(proposal, account, revealed, amounts) values (?, ?, 1, ?)
			on conflict (proposal, account) do update set
			revealed = 1, amounts = excluded.amounts`,
			ev.ID, ev.Member, string(raw))
		return err
	case "counted":
		return note(tx, "vote_counted", at, map[string]any{"id": ev.ID,
			"passed": ev.Passed})
	}
	return nil
}

func closed(t string) int64 {
	p, err := time.Parse(time.RFC3339, t)
	if err != nil {
		return 0
	}
	return p.Unix()
}

// Members implements clan.Ledger's list: the members, in the order they
// joined.
func (c *Copy) Members(ctx context.Context) ([]string, error) {
	rows, err := c.db.QueryContext(ctx,
		`select account from members order by seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Invitations lists the invitations that are open.
func (c *Copy) Invitations(ctx context.Context) ([]clan.Invitation, error) {
	rows, err := c.db.QueryContext(ctx,
		`select invitee, sponsor, at from invites order by invitee`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []clan.Invitation{}
	for rows.Next() {
		var i clan.Invitation
		if err := rows.Scan(&i.Invitee, &i.Sponsor, &i.At); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Ballots lists who sealed a ballot on a proposal, and what those who
// showed theirs gave.
func (c *Copy) Ballots(
	ctx context.Context, id int,
) ([]votes.BallotInfo, error) {
	rows, err := c.db.QueryContext(ctx, `select account, hash, revealed,
		amounts from ballots where proposal = ? order by seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []votes.BallotInfo{}
	for rows.Next() {
		var b votes.BallotInfo
		var raw sql.NullString
		if err := rows.Scan(&b.Account, &b.Hash, &b.Revealed,
			&raw); err != nil {
			return nil, err
		}
		if raw.Valid {
			if err := json.Unmarshal([]byte(raw.String),
				&b.Amounts); err != nil {
				return nil, err
			}
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Since implements api.Notices: the notices after the cursor, which is the
// number of the last one the caller has.
func (c *Copy) Since(
	ctx context.Context, cursor string, limit int,
) ([]api.Notice, string, error) {
	var last int64
	if err := c.db.QueryRowContext(ctx,
		`select coalesce(max(id), 0) from notices`).Scan(&last); err != nil {
		return nil, "", err
	}
	from, _ := strconv.ParseInt(cursor, 10, 64)
	if from < 0 || from > last {
		from = 0
	}
	rows, err := c.db.QueryContext(ctx, `select id, type, at, data
		from notices where id > ? order by id limit ?`, from, limit)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []api.Notice{}
	next := from
	for rows.Next() {
		var n api.Notice
		var id int64
		var raw string
		if err := rows.Scan(&id, &n.Type, &n.At, &raw); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal([]byte(raw), &n.Data); err != nil {
			return nil, "", err
		}
		n.Cursor = strconv.FormatInt(id, 10)
		next = id
		out = append(out, n)
	}
	return out, strconv.FormatInt(next, 10), rows.Err()
}

// Chain is the reader and the copy together: the ledgers the API wants.
type Chain struct {
	*Reader
	*Copy
}
