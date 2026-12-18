package api_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/interlinked-project/clan/modules/fake"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

const (
	clanID  = "CCLAN"
	votesID = "CVOTES"
	base    = "/api/v1/"
)

type rig struct {
	t     *testing.T
	chain *fake.Chain
	srv   *httptest.Server
	who   []string
}

func newRig(t *testing.T, n int) *rig {
	t.Helper()
	var who []string
	for i := 1; i <= n; i++ {
		who = append(who, fake.Address(byte(i)))
	}
	chain, err := fake.New(clanID, votesID, who[:3])
	if err != nil {
		t.Fatal(err)
	}
	chain.Advance(10) // a vote opened the second someone joined excludes them
	srv := httptest.NewServer(api.New(api.Services{
		ClanID: clanID, VotesID: votesID, Clan: chain, Votes: chain,
		Texts: chain, Notices: chain, Relay: chain,
	}))
	t.Cleanup(srv.Close)
	return &rig{t, chain, srv, who}
}

func (r *rig) get(path string, into any) int {
	r.t.Helper()
	resp, err := http.Get(r.srv.URL + base + path)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil && resp.StatusCode == 200 {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			r.t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func (r *rig) post(path string, in, out any) int {
	r.t.Helper()
	b, _ := json.Marshal(in)
	resp, err := http.Post(
		r.srv.URL+base+path, "application/json", bytes.NewReader(b))
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == 200 {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

// do prepares a request and relays what the member "signs" (the call as it
// was prepared), the way a page would.
func (r *rig) do(req api.Request) int {
	r.t.Helper()
	var p api.Prepared
	if code := r.post("tx/prepare", req, &p); code != 200 {
		return code
	}
	if p.Words == "" {
		r.t.Fatal("a prepared call must say what it does in plain words")
	}
	signed := api.Signed{Account: req.Account, Call: p.Call}
	return r.post("tx/relay", signed, nil)
}

func fp(s string) string { return strings.Repeat(s, 64)[:64] }

func TestReadsAndTheCharter(t *testing.T) {
	r := newRig(t, 4)
	var info map[string]any
	if r.get("clan/"+clanID+"/info", &info) != 200 {
		t.Fatal("info")
	}
	if info["members"].(float64) != 3 || info["votes"] != votesID {
		t.Fatalf("info: %v", info)
	}
	var list struct{ Members []string }
	r.get("clan/"+clanID+"/members", &list)
	if len(list.Members) != 3 {
		t.Fatalf("members: %v", list)
	}
	if r.get("clan/"+clanID+"/members/"+r.who[3], nil) != 404 {
		t.Fatal("a stranger is not a member")
	}
	if r.get("clan/CELSE/info", nil) != 404 {
		t.Fatal("another clan is not served here")
	}
}

func TestInviteAndAcceptThenANoticeFollows(t *testing.T) {
	r := newRig(t, 4)
	if c := r.do(api.Request{
		Account: r.who[0], Do: "invite", Invitee: r.who[3]}); c != 200 {
		t.Fatalf("invite: %d", c)
	}
	if c := r.do(api.Request{
		Account: r.who[3], Do: "accept", Version: 1}); c != 200 {
		t.Fatalf("accept: %d", c)
	}
	var m map[string]any
	r.get("clan/"+clanID+"/members/"+r.who[3], &m)
	if m["sponsor"] != r.who[0] || m["weight"].(float64) != 1 {
		t.Fatalf("member: %v", m)
	}
	var n struct {
		Notices []api.Notice
		Cursor  string
	}
	r.get("notices?since=3", &n) // the three founders came first
	types := []string{}
	for _, x := range n.Notices {
		types = append(types, x.Type)
	}
	if strings.Join(types, ",") != "invited,joined" {
		t.Fatalf("notices: %v", types)
	}
	var again struct{ Notices []api.Notice }
	r.get("notices?since="+n.Cursor, &again)
	if len(again.Notices) != 0 {
		t.Fatal("nothing new after the cursor")
	}
}

func TestMistakesAreRefusedBeforeSigning(t *testing.T) {
	r := newRig(t, 4)
	for _, bad := range []api.Request{
		{Account: r.who[0], Do: "invite"},
		{Account: r.who[0], Do: "declare", Role: "operator"},
		{Account: r.who[0], Do: "commit", ID: 0, Hash: "zz"},
		{Account: r.who[0], Do: "nothing"},
		{Do: "leave"},
	} {
		if c := r.post("tx/prepare", bad, nil); c != 422 {
			t.Fatalf("%+v: status %d", bad, c)
		}
	}
	// a stranger may not commit
	if c := r.post("tx/prepare", api.Request{
		Account: r.who[3], Do: "commit", ID: 0, Hash: fp("a")}, nil); c != 422 {
		t.Fatalf("stranger: %d", c)
	}
}

// A whole vote: open, commit, reveal, count, carry out.
func TestAVoteFromOpeningToApplying(t *testing.T) {
	r := newRig(t, 4)
	text := "Give " + r.who[1] + " the operator role."
	textFp := r.chain.Text(text)
	item := fp("c")
	now := r.chain.Now()
	if c := r.do(api.Request{Account: r.who[0], Do: "propose", Kind: "rule",
		Fingerprint: textFp, Items: []string{item}, Opens: &now,
		Ends: now + 3*24*3600}); c != 200 {
		t.Fatalf("propose: %d", c)
	}
	var p votes.Proposal
	r.get("votes/"+votesID+"/proposals/0", &p)
	if p.Status != votes.Voting || len(p.Items) != 1 {
		t.Fatalf("proposal: %+v", p)
	}
	// the text is served and checked against its fingerprint
	resp, _ := http.Get(r.srv.URL + base + "votes/" + votesID +
		"/proposals/0/info")
	var got struct{ Type, Encoding, Data string }
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if got.Data != text || got.Encoding != "utf8" {
		t.Fatalf("info: %+v", got)
	}
	// three members commit "for" with their own salts
	salts := map[string][32]byte{}
	for i := 0; i < 3; i++ {
		who := r.who[i]
		var salt [32]byte
		salt[0] = byte(i + 1)
		salts[who] = salt
		h, _ := votes.BallotHash(0, who, []int32{100}, salt)
		if c := r.do(api.Request{Account: who, Do: "commit", ID: 0,
			Hash: hex.EncodeToString(h[:])}); c != 200 {
			t.Fatalf("commit: %d", c)
		}
	}
	// too early to reveal
	revealReq := func(i int, amounts []int32, salt [32]byte) api.Request {
		return api.Request{Account: r.who[i], Do: "reveal", ID: 0,
			Amounts: amounts, Salt: hex.EncodeToString(salt[:])}
	}
	if c := r.do(revealReq(0, []int32{100}, salts[r.who[0]])); c != 422 {
		t.Fatalf("early reveal: %d", c)
	}
	r.chain.Advance(3 * 24 * 3600)
	// a different ballot or a wrong salt is refused before signing
	if c := r.post("tx/prepare",
		revealReq(0, []int32{-100}, salts[r.who[0]]), nil); c != 422 {
		t.Fatalf("wrong amounts: %d", c)
	}
	if c := r.post("tx/prepare",
		revealReq(0, []int32{500}, salts[r.who[0]]), nil); c != 422 {
		t.Fatalf("over budget: %d", c)
	}
	for i := 0; i < 3; i++ {
		if c := r.do(revealReq(i, []int32{100}, salts[r.who[i]])); c != 200 {
			t.Fatalf("reveal: %d", c)
		}
	}
	r.chain.Advance(24 * 3600)
	fin := api.Request{Account: r.who[0], Do: "finish", ID: 0}
	if c := r.do(fin); c != 200 {
		t.Fatalf("finish: %d", c)
	}
	r.get("votes/"+votesID+"/proposals/0", &p)
	if p.Status != votes.Passed || p.Scores[0] != 300 {
		t.Fatalf("counted: %+v", p)
	}
	act := &api.Action{
		Type: "grant_role", Role: "operator", Who: r.who[1]}
	// as another kind it is refused by the contract's rule
	bad := &api.Action{Type: "remove", Who: r.who[2]}
	if c := r.do(api.Request{Account: r.who[0], Do: "apply", ID: 0,
		Action: bad}); c != 422 {
		t.Fatalf("wrong kind: %d", c)
	}
	if c := r.do(api.Request{Account: r.who[0], Do: "apply", ID: 0,
		Action: act}); c != 200 {
		t.Fatalf("apply: %d", c)
	}
	var m map[string]any
	r.get("clan/"+clanID+"/members/"+r.who[1], &m)
	if roles := m["roles"].([]any); len(roles) != 1 || roles[0] != "operator" {
		t.Fatalf("roles: %v", m["roles"])
	}
	if c := r.do(api.Request{Account: r.who[0], Do: "apply", ID: 0,
		Action: act}); c != 422 {
		t.Fatalf("twice: %d", c)
	}
}

func TestProposingNeedsBothTimes(t *testing.T) {
	r := newRig(t, 4)
	now := r.chain.Now()
	req := api.Request{Account: r.who[0], Do: "propose", Kind: "rule",
		Fingerprint: fp("a"), Items: []string{fp("c")}}
	if c := r.do(req); c != 422 {
		t.Fatalf("no times: %d", c)
	}
	req.Opens, req.Ends = &now, now
	if c := r.do(req); c != 422 {
		t.Fatalf("finish not after the opening: %d", c)
	}
}

func jsonDecode(resp *http.Response, into any) error {
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(into)
}
