package chain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/interlinked-project/clan/modules/client/rpc"
)

// Events returns the events kept, in the order of the ledger, after the
// event with this id ("" for all of them).
func (c *Copy) Events(
	ctx context.Context, after string, limit int,
) ([]rpc.Event, error) {
	rows, err := c.db.QueryContext(ctx, `select body from events
		where id > ? order by id limit ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rpc.Event{}
	for rows.Next() {
		var raw string
		var e rpc.Event
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Digest is one number for all the events up to an id (inclusive; "" for
// all): each event is folded into a SHA-256 chain, so two copies that agree
// on it hold the same events in the same order. It also says the id of the
// last event it covers.
func (c *Copy) Digest(
	ctx context.Context, upto string,
) (string, string, error) {
	q := `select id, contract, body from events order by id`
	args := []any{}
	if upto != "" {
		q = `select id, contract, body from events where id <= ?
			order by id`
		args = append(args, upto)
	}
	rows, err := c.db.QueryContext(ctx, q, args...)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	sum := sha256.Sum256(nil)
	last := ""
	for rows.Next() {
		var id, contract, body string
		if err := rows.Scan(&id, &contract, &body); err != nil {
			return "", "", err
		}
		var e rpc.Event
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			return "", "", err
		}
		sum = fold(sum, e)
		last = id
	}
	return hex.EncodeToString(sum[:]), last, rows.Err()
}

// fold adds one event to the chain. What is folded is what was on the
// ledger, not what a server added to it.
func fold(prev [32]byte, e rpc.Event) [32]byte {
	h := sha256.New()
	h.Write(prev[:])
	for _, part := range []string{e.ID, e.ContractID,
		strings.Join(e.Topic, ","), e.Value,
		strconv.FormatBool(e.Successful)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// shareLimit is the most events one answer holds.
const shareLimit = 500

// Share serves the copy's events to another operator, under
//
//	/events?after=<id>&limit=<n>   the events after that id
//	/digest?upto=<id>              the digest of the events up to that id
//
// The events are public on the ledger already; sharing them shows nothing
// more. The one asking does not have to believe what it is given: see Adopt.
func Share(c *Copy) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > shareLimit {
			limit = shareLimit
		}
		list, err := c.Events(r.Context(), r.URL.Query().Get("after"), limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sayJSON(w, map[string]any{"clan": c.clan, "votes": c.votes,
			"events": list})
	})
	mux.HandleFunc("GET /digest", func(w http.ResponseWriter, r *http.Request) {
		d, last, err := c.Digest(r.Context(), r.URL.Query().Get("upto"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sayJSON(w, map[string]any{"clan": c.clan, "votes": c.votes,
			"upto": last, "digest": d})
	})
	return mux
}

func sayJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
