package chain

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/interlinked-project/clan/modules/client/submit"
	"github.com/stellar/go/keypair"
	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

func b64(t *testing.T, v xdr.ScVal) string {
	t.Helper()
	s, err := xdr.MarshalBase64(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func account(t *testing.T) string {
	t.Helper()
	k, err := keypair.Random()
	if err != nil {
		t.Fatal(err)
	}
	return k.Address()
}

func contract(b byte) string {
	id := make([]byte, 32)
	id[0] = b
	s, _ := strkey.Encode(strkey.VersionByteContract, id)
	return s
}

func addr(t *testing.T, s string) xdr.ScVal {
	t.Helper()
	a, err := scv.Addr(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

type events struct {
	t     *testing.T
	clan  string
	votes string
	list  []rpc.Event
}

func (e *events) add(
	who string, topics []xdr.ScVal, value xdr.ScVal,
) {
	// the network's ids: ledger, transaction and event, zero-padded so that
	// they sort in the order of the ledger
	ev := rpc.Event{ContractID: who, Successful: true,
		ID:     fmt.Sprintf("%019d-%010d", (100+len(e.list))<<32, 1),
		Ledger: int64(100 + len(e.list)), Value: b64(e.t, value),
		LedgerClosed: "2026-12-17T10:00:00Z"}
	for _, x := range topics {
		ev.Topic = append(ev.Topic, b64(e.t, x))
	}
	e.list = append(e.list, ev)
}

func (e *events) clanEvent(name, topic string, f map[string]xdr.ScVal) {
	e.add(e.clan, []xdr.ScVal{scv.Sym(name), addr(e.t, topic)}, scv.Map(f))
}

func (e *events) votesEvent(
	name string, id int, who string, f map[string]xdr.ScVal,
) {
	topics := []xdr.ScVal{scv.Sym(name), scv.U32(id)}
	if who != "" {
		topics = append(topics, addr(e.t, who))
	}
	e.add(e.votes, topics, scv.Map(f))
}

func story(t *testing.T) (*events, []string) {
	a, b, c, d := account(t), account(t), account(t), account(t)
	e := &events{t: t, clan: contract(1), votes: contract(2)}
	for _, m := range []string{a, b, c} {
		e.clanEvent("joined", m, map[string]xdr.ScVal{
			"sponsor": addr(t, a)})
	}
	e.clanEvent("invited", d, map[string]xdr.ScVal{"sponsor": addr(t, a)})
	e.clanEvent("invited", b, map[string]xdr.ScVal{"sponsor": addr(t, a)})
	e.clanEvent("withdrawn", b, map[string]xdr.ScVal{"sponsor": addr(t, a)})
	e.clanEvent("left", c, map[string]xdr.ScVal{
		"removed": {Type: xdr.ScValTypeScvBool, B: ptr(true)}})
	e.votesEvent("proposed", 0, "", map[string]xdr.ScVal{
		"kind": scv.Sym("rule"), "opens": scv.U64(1), "ends": scv.U64(5),
		"reveal_ends": scv.U64(9)})
	h := make([]byte, 32)
	e.votesEvent("committed", 0, a, map[string]xdr.ScVal{
		"hash": scv.RawBytes(h)})
	e.votesEvent("committed", 0, b, map[string]xdr.ScVal{
		"hash": scv.RawBytes(h)})
	e.votesEvent("revealed", 0, a, map[string]xdr.ScVal{
		"amounts": scv.Vec(scv.I32(300), scv.I32(-100))})
	// an event of a call that was undone changes nothing
	e.clanEvent("joined", d, map[string]xdr.ScVal{"sponsor": addr(t, a)})
	e.list[len(e.list)-1].Successful = false
	return e, []string{a, b, c, d}
}

func ptr[T any](v T) *T { return &v }

func TestTheCopyAddsEventsUpToTheState(t *testing.T) {
	e, who := story(t)
	c, err := NewCopy(filepath.Join(t.TempDir(), "copy.db"), e.clan,
		e.votes, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	for _, ev := range e.list {
		if err := c.Apply(ev); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	m, _ := c.Members(ctx)
	if !slices.Equal(m, []string{who[0], who[1]}) {
		t.Fatalf("members %v", m)
	}
	inv, _ := c.Invitations(ctx)
	if len(inv) != 1 || inv[0].Invitee != who[3] || inv[0].Sponsor != who[0] ||
		inv[0].At == 0 {
		t.Fatalf("invitations %+v", inv)
	}
	bs, _ := c.Ballots(ctx, 0)
	if len(bs) != 2 || !bs[0].Revealed ||
		!slices.Equal(bs[0].Amounts, []int32{300, -100}) ||
		bs[1].Revealed || bs[1].Amounts != nil {
		t.Fatalf("ballots %+v", bs)
	}
	n, next, _ := c.Since(ctx, "", 100)
	if len(n) != 8 || next != "8" || n[7].Type != "vote_opened" {
		t.Fatalf("notices %d %s %+v", len(n), next, n)
	}
	if n[0].Cursor != "1" || n[0].Type != "joined" {
		t.Fatalf("%+v", n[0])
	}
	n2, _, _ := c.Since(ctx, next, 100)
	if len(n2) != 0 {
		t.Fatal("nothing after the last notice")
	}
}

func TestPollingPagesAndResumes(t *testing.T) {
	e, who := story(t)
	calls := []map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		var req struct {
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls = append(calls, req.Params)
		page := rpc.EventsPage{LatestLedger: 500, Cursor: "c1",
			Events: e.list}
		if _, ok := req.Params["startLedger"]; !ok {
			page.Events = nil // resuming: nothing new
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": page})
		_, _ = w.Write(out)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "copy.db")
	c, _ := NewCopy(path, e.clan, e.votes, 100)
	t.Cleanup(func() { c.Close() })
	n, err := c.Poll(context.Background(), rpc.New(srv.URL))
	if err != nil || n != len(e.list) {
		t.Fatalf("%d %v", n, err)
	}
	if calls[0]["startLedger"] != float64(100) {
		t.Fatalf("first call: %v", calls[0])
	}
	// a new copy from the file carries on from the cursor, not the start
	again, err := NewCopy(path, e.clan, e.votes, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	m, _ := again.Members(context.Background())
	if !slices.Equal(m, []string{who[0], who[1]}) {
		t.Fatalf("members after reload %v", m)
	}
	_, err = again.Poll(context.Background(), rpc.New(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	last := calls[len(calls)-1]
	if _, ok := last["startLedger"]; ok ||
		last["pagination"].(map[string]any)["cursor"] != "c1" {
		t.Fatalf("resume must use the cursor only: %v", last)
	}
	if _, err := NewCopy(path, contract(9), e.votes, 100); err == nil {
		t.Fatal("a copy of other contracts must be refused")
	}
}

func TestAPageThatFailsLeavesNothingOfItself(t *testing.T) {
	e, who := story(t)
	bad := e.list[0]
	bad.ID, bad.Value = "9999999999999999999-0000000001", "AAAA"
	page := append(append([]rpc.Event{}, e.list[:2]...), bad)
	srv := httptest.NewServer(http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": rpc.EventsPage{LatestLedger: 500, Cursor: "c9",
				Events: page}})
		_, _ = w.Write(out)
	}))
	defer srv.Close()
	c, err := NewCopy(filepath.Join(t.TempDir(), "copy.db"), e.clan,
		e.votes, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if _, err := c.Poll(context.Background(),
		rpc.New(srv.URL)); err == nil {
		t.Fatal("a page with an unreadable event must fail")
	}
	m, _ := c.Members(context.Background())
	n, _, _ := c.Since(context.Background(), "", 10)
	if len(m) != 0 || len(n) != 0 {
		t.Fatalf("part of a failed page was kept: %v %d %v", m, len(n), who)
	}
	var cursor string
	_ = c.db.QueryRow(`select v from meta where k='cursor'`).Scan(&cursor)
	if cursor != "" {
		t.Fatalf("the cursor moved to %q", cursor)
	}
}

func TestReadingByTheSimulationOfViews(t *testing.T) {
	clanID, votesID := contract(1), contract(2)
	a := account(t)
	answer := map[string]xdr.ScVal{
		"member_count": scv.U32(3), "total_weight": scv.U32(35),
		"charter": scv.Vec(scv.U32(1), scv.RawBytes(make([]byte, 32))),
		"votes":   addr(t, votesID),
		"member": scv.Map(map[string]xdr.ScVal{
			"sponsor": addr(t, a), "since": scv.U64(1000),
			"roles": scv.U32(1), "standing": scv.U32(1),
			"charter": scv.U32(1)}),
		"weight":         scv.U32(8),
		"proposal_count": scv.U32(2),
		"status":         scv.Variant("Voting"),
		"ballot_of":      scv.Void(),
		"proposal": scv.Map(map[string]xdr.ScVal{
			"kind": scv.Sym("heavy"), "fingerprint": scv.RawBytes(
				make([]byte, 32)),
			"options":  scv.Vec(scv.RawBytes(make([]byte, 32))),
			"proposer": addr(t, a), "subject": scv.Void(),
			"opens": scv.U64(1), "made": scv.U64(2), "ends": scv.U64(3),
			"reveal_ends": scv.U64(4),
			"rule":        Rule("TwoThirds", 60, 3), "epoch": scv.U32(0),
			"total": scv.U32(35), "heads": scv.U32(6),
			"scores": scv.Vec(scv.U32(0)), "top_weight": scv.U32(0),
			"top_scores": scv.Vec(), "taking_part": scv.U32(8),
			"revealed": scv.U32(1), "done": scv.Bool(false),
			"order": scv.Vec(), "settled": scv.Vec(),
			"passed": scv.Bool(false), "used": scv.Bool(false)}),
	}
	seen := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		var req struct {
			Params struct {
				Transaction string `json:"transaction"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var env xdr.TransactionEnvelope
		raw := req.Params.Transaction
		if err := xdr.SafeUnmarshalBase64(raw, &env); err != nil {
			t.Error(err)
		}
		op := env.Operations()[0].Body.InvokeHostFunctionOp
		fn := string(op.HostFunction.InvokeContract.FunctionName)
		seen = append(seen, fn)
		res := map[string]any{"results": []any{map[string]string{
			"xdr": b64(t, answer[fn])}}, "latestLedger": 5}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": res})
		_, _ = w.Write(out)
	}))
	defer srv.Close()
	r := &Reader{RPC: rpc.New(srv.URL), Clan: clanID, Votes: votesID,
		Source: a}
	ctx := context.Background()
	info, err := r.Info(ctx)
	if err != nil || info.Members != 3 || info.TotalWeight != 35 ||
		info.Charter.Version != 1 || info.Votes != votesID {
		t.Fatalf("%+v %v", info, err)
	}
	m, ok, err := r.Member(ctx, a)
	if err != nil || !ok || m.Weight != 8 || m.Standing != "partner" ||
		m.Sponsor != a || m.Since != 1000 {
		t.Fatalf("%+v %v", m, err)
	}
	if n, err := r.Count(ctx); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	if _, ok, err := r.Ballot(ctx, 0, a); err != nil || ok {
		t.Fatalf("no ballot yet: %v %v", ok, err)
	}
	p, err := r.Proposal(ctx, 1)
	if err != nil || p.Kind != "heavy" || p.Status != "voting" ||
		p.Rule.Threshold != "two_thirds" || p.Rule.QuorumPct != 60 ||
		p.Total != 35 || p.Heads != 6 || len(p.Items) != 1 ||
		p.Proposer != a || p.Made != 2 || p.TakingPart != 8 {
		t.Fatalf("%+v %v", p, err)
	}
	if !slices.Contains(seen, "total_weight") {
		t.Fatalf("calls %v", seen)
	}
	_ = submit.Testnet
}

func TestArgumentsBecomeTheValuesTheContractTakes(t *testing.T) {
	a, b := account(t), account(t)
	h := "00000000000000000000000000000000000000000000000000000000000000ab"
	for _, c := range []struct {
		fn   string
		in   []any
		want int
		bad  bool
	}{
		{"commit", []any{a, 0, h}, 3, false},
		{"reveal", []any{a, 1, []int32{300, -100}, h}, 4, false},
		{"propose", []any{a, "rule", h, []string{h, h}, nil, 5, 9}, 7,
			false},
		{"propose", []any{a, "rule", h, []string{h}, b, 5, 9}, 7, false},
		{"finish", []any{a, 3}, 1, false},
		{"apply", []any{a, 0, map[string]any{"type": "grant_role",
			"role": "operator", "who": b}}, 3, false},
		{"apply", []any{a, 0, map[string]any{"type": "set_role_weight",
			"role": "partner", "weight": 8}}, 3, false},
		{"apply", []any{a, 0, map[string]any{"type": "set_rule",
			"kind": "rule", "threshold": "majority", "quorum_pct": 50,
			"min_members": 2}}, 3, false},
		{"declare", []any{a, "partner"}, 2, false},
		{"commit", []any{a, 0, "abc"}, 0, true},
		{"commit", []any{a, -1, h}, 0, true},
		{"declare", []any{a, "king"}, 0, true},
		{"apply", []any{a, 0, map[string]any{"type": "set_role_weight",
			"role": "partner", "weight": 101}}, 0, true},
		{"nonsense", []any{a}, 0, true},
		{"commit", []any{a, 0}, 0, true},
	} {
		got, err := Args(c.fn, c.in)
		if c.bad != (err != nil) || len(got) != c.want {
			t.Errorf("%s %v: %d values, %v", c.fn, c.in, len(got), err)
		}
	}
}
