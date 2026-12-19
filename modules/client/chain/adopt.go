package chain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/interlinked-project/clan/modules/client/rpc"
)

// Check is what a new copy must pass before it is taken. It is given the
// copy and may read the ledger to compare. See Verify.
type Check func(context.Context, *Copy) error

// Adopt makes the copy at path from another operator's. The first peer
// gives the events, in full, from the start; nothing of the old copy is
// trusted or merged. They go into a new file, which is then:
//
//   - compared with every other peer by digest: the events must be the same
//     as theirs, as far as they have them, so one operator cannot give a
//     history the others do not hold;
//   - checked against the ledger by check (members, ballots).
//
// Only then does it replace the old file, which is kept beside it as
// path.before-adopt. A peer is the base address of one clan on an
// operator's API, for example http://host:8490/api/v1/clan/C... The copy
// must not be open while this runs.
func Adopt(
	ctx context.Context, path, clanID, votesID string, start int64,
	peers []string, check Check,
) (int, error) {
	if len(peers) == 0 {
		return 0, errors.New("name at least one operator to copy from")
	}
	tmp := path + ".adopt"
	removeFiles(tmp)
	c, err := NewCopy(tmp, clanID, votesID, start)
	if err != nil {
		return 0, err
	}
	n, err := c.fill(ctx, peers[0])
	if err == nil {
		err = c.agree(ctx, peers[1:])
	}
	if err == nil && check != nil {
		if err = check(ctx, c); err != nil {
			err = fmt.Errorf("it does not match the ledger: %w", err)
		}
	}
	if cerr := c.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		removeFiles(tmp)
		return 0, err
	}
	if _, serr := os.Stat(path); serr == nil {
		if err := os.Rename(path, path+".before-adopt"); err != nil {
			return 0, err
		}
	}
	for _, ext := range []string{"-wal", "-shm"} {
		os.Remove(path + ext)
	}
	return n, os.Rename(tmp, path)
}

func removeFiles(path string) {
	for _, ext := range []string{"", "-wal", "-shm"} {
		os.Remove(path + ext)
	}
}

var peerHTTP = &http.Client{Timeout: 30 * time.Second}

func get(ctx context.Context, u string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	res, err := peerHTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", u, res.StatusCode)
	}
	return json.Unmarshal(body, into)
}

// fill takes every event of a peer, in order, a page at a time.
func (c *Copy) fill(ctx context.Context, peer string) (int, error) {
	total, after := 0, ""
	var last rpc.Event
	for {
		var page struct {
			Clan   string      `json:"clan"`
			Votes  string      `json:"votes"`
			Events []rpc.Event `json:"events"`
		}
		err := get(ctx, peer+"/copy/events?limit="+
			fmt.Sprint(shareLimit)+"&after="+url.QueryEscape(after), &page)
		if err != nil {
			return total, err
		}
		if page.Clan != c.clan || page.Votes != c.votes {
			return total, errors.New("that operator keeps other contracts")
		}
		if len(page.Events) == 0 {
			break
		}
		for _, e := range page.Events {
			if e.ID <= after || (e.ContractID != c.clan &&
				e.ContractID != c.votes) {
				return total, fmt.Errorf("event %q is out of order or "+
					"not of these contracts", e.ID)
			}
			after = e.ID
		}
		err = c.write(ctx, func(tx *sql.Tx) error {
			for _, e := range page.Events {
				if err := c.apply(tx, e); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return total, err
		}
		total += len(page.Events)
		last = page.Events[len(page.Events)-1]
	}
	if total == 0 {
		return 0, errors.New("that operator has no events")
	}
	// carry on from the last event: the network's cursor is its id
	token := last.PagingToken
	if token == "" {
		token = last.ID
	}
	return total, c.write(ctx, func(tx *sql.Tx) error {
		if err := c.setMeta(tx, "cursor", token); err != nil {
			return err
		}
		return c.setMeta(tx, "ledger", fmt.Sprint(last.Ledger))
	})
}

// agree compares the digest with each other peer's. A peer that has fewer
// events is compared as far as it goes.
func (c *Copy) agree(ctx context.Context, peers []string) error {
	_, last, err := c.Digest(ctx, "")
	if err != nil {
		return err
	}
	for _, p := range peers {
		var d struct {
			Clan   string `json:"clan"`
			Votes  string `json:"votes"`
			Upto   string `json:"upto"`
			Digest string `json:"digest"`
		}
		if err := get(ctx, p+"/copy/digest?upto="+
			url.QueryEscape(last), &d); err != nil {
			return err
		}
		if d.Clan != c.clan || d.Votes != c.votes || d.Upto == "" {
			return fmt.Errorf("%s has no history of these contracts", p)
		}
		mine, _, err := c.Digest(ctx, d.Upto)
		if err != nil {
			return err
		}
		if mine != d.Digest {
			return fmt.Errorf("%s holds other events than the first "+
				"operator, up to %s", p, d.Upto)
		}
	}
	return nil
}
