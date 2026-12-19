package api

import (
	"net/http"
	"sort"
	"strconv"

	"github.com/interlinked-project/clan/modules/client/entry"
)

// info is about the operator and never names a clan.
func (s Services) info(w http.ResponseWriter, _ *http.Request) {
	reply(w, map[string]any{
		"api": Version, "operator": s.Operator,
		"blocks": []string{"clan", "votes"},
	})
}

type listed struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Entry   string `json:"entry"`
	Members int    `json:"members"`
}

// list answers with the clans this operator serves that name it in their
// entry record and let themselves be listed. A clan that has named no entry
// yet, or chose not to be listed, is served by its id but not listed. ids
// come in order; `before` is the last one the caller got.
func (s Services) list(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			http.Error(w, "bad limit", http.StatusBadRequest)
			return
		}
		limit = min(n, 100)
	}
	before := r.URL.Query().Get("before")
	ids := s.Hub.IDs()
	sort.Strings(ids)
	out := []listed{}
	for _, id := range ids {
		if before != "" && id <= before {
			continue
		}
		if len(out) == limit {
			break
		}
		c, _ := s.Hub.Get(id)
		rec, ok, err := c.Entry.Entry(r.Context())
		if err != nil || !ok || !rec.Listed ||
			(s.Operator != "" && !rec.Names(s.Operator)) {
			continue
		}
		in, err := c.Clan.Info(r.Context())
		if err != nil {
			continue
		}
		out = append(out, listed{id, rec.Name, rec.Info, in.Members})
	}
	reply(w, map[string]any{"clans": out})
}

// clanInfo is the clan's entry record and its live numbers. The entry is
// null until the clan has named one.
func (s *Served) clanInfo(w http.ResponseWriter, r *http.Request) {
	in, err := s.Clan.Info(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	var rec *entry.Record
	if got, ok, err := s.Entry.Entry(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	} else if ok {
		rec = &got
	}
	reply(w, map[string]any{
		"entry": rec, "charter": in.Charter, "members": in.Members,
		"total_weight": in.TotalWeight, "votes": in.Votes,
	})
}
