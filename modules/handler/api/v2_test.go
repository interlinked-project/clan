package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/interlinked-project/clan/modules/client/document"
	"github.com/interlinked-project/clan/modules/client/entry"
	"github.com/interlinked-project/clan/modules/fake"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

// demo is the demo clan behind the real routes, with the access rule given.
func demo(t *testing.T, access *api.Access) (*fake.Chain, *httptest.Server) {
	t.Helper()
	chain, _ := fake.Demo()
	srv := httptest.NewServer(api.New(api.Services{
		Operator: fake.DemoOperator(),
		Hub: api.Fixed{{ClanID: fake.DemoClan, VotesID: fake.DemoVotes,
			Clan: chain, Votes: chain, Texts: chain, Entry: chain,
			Notices: chain, Relay: chain, Access: access}},
	}))
	t.Cleanup(srv.Close)
	return chain, srv
}

func ask(
	t *testing.T, srv *httptest.Server, path, auth string, into any,
) int {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+"/api/v1/"+path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil && resp.StatusCode == 200 {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

const dc = "clan/" + fake.DemoClan + "/"

func TestTheOperatorCallIsAboutTheOperatorOnly(t *testing.T) {
	_, srv := demo(t, &api.Access{})
	var in struct {
		API      int
		Operator string
		Blocks   []string
	}
	if ask(t, srv, "info", "", &in) != 200 || in.API != 1 ||
		in.Operator != fake.DemoOperator() || len(in.Blocks) != 2 {
		t.Fatalf("%+v", in)
	}
	var raw map[string]any
	ask(t, srv, "info", "", &raw)
	if _, named := raw["clan"]; named {
		t.Fatal("/info names a clan")
	}
}

func TestTheClanListHasOnlyListedClansThatNameTheOperator(t *testing.T) {
	chain, srv := demo(t, &api.Access{})
	var list struct {
		Clans []struct {
			ID, Name, Entry string
			Members         int
		}
	}
	if ask(t, srv, "clan", "", &list) != 200 || len(list.Clans) != 1 ||
		list.Clans[0].ID != fake.DemoClan || list.Clans[0].Members != 3 ||
		list.Clans[0].Name != "Demo clan" || len(list.Clans[0].Entry) != 64 {
		t.Fatalf("%+v", list)
	}
	// a clan that chooses not to be listed is reached only by its id
	chain.SetEntry(fake.DemoEntry, entry.Record{Name: "Hidden", Listed: false,
		Operators: []entry.Operator{{Account: fake.DemoOperator()}}})
	list.Clans = nil
	ask(t, srv, "clan", "", &list)
	if len(list.Clans) != 0 {
		t.Fatalf("an unlisted clan is listed: %+v", list)
	}
	if ask(t, srv, dc+"info", "", nil) != 200 {
		t.Fatal("an unlisted clan is still served by its id")
	}
	// a clan whose entry names another operator is not this one's
	chain.SetEntry(fake.DemoEntry, entry.Record{Listed: true,
		Operators: []entry.Operator{{Account: fake.Address(77)}}})
	ask(t, srv, "clan", "", &list)
	if len(list.Clans) != 0 {
		t.Fatalf("another operator's clan is listed: %+v", list)
	}
}

func TestEveryClanCallNamesTheClanAndTheVotesIdIsNeverInThePath(t *testing.T) {
	_, srv := demo(t, &api.Access{})
	for _, p := range []string{"info", "members", "invitations", "charter",
		"proposals", "proposals/0", "proposals/0/items", "proposals/0/text",
		"proposals/0/ballots", "notices"} {
		if c := ask(t, srv, dc+p, "", nil); c != 200 {
			t.Errorf("%s: %d", p, c)
		}
	}
	if ask(t, srv, "clan/CNOPE/info", "", nil) != 404 {
		t.Fatal("an unknown clan is a 404")
	}
	// the old routes are gone
	for _, p := range []string{"notices", "texts/" + fp("a"),
		dc + "proposals/0/info", "tx/prepare"} {
		if c := ask(t, srv, p, "", nil); c != 404 && c != 405 {
			t.Errorf("/%s still answers: %d", p, c)
		}
	}
	resp, err := http.Post(srv.URL+"/api/v1/texts", "text/plain",
		strings.NewReader("x"))
	if err != nil || resp.StatusCode != 404 && resp.StatusCode != 405 {
		t.Fatalf("POST /texts: %v %v", resp, err)
	}
}

func TestTheVotesBlocksOwnApiAnswersWithTheElectorate(t *testing.T) {
	_, srv := demo(t, &api.Access{})
	var p struct {
		votes.Proposal
		Electorate struct {
			Members     int `json:"members"`
			TotalWeight int `json:"total_weight"`
		} `json:"electorate"`
	}
	for _, path := range []string{
		"votes/" + fake.DemoVotes + "/proposals/0", dc + "proposals/0"} {
		if ask(t, srv, path, "", &p) != 200 || p.Electorate.Members == 0 ||
			p.Electorate.Members != p.Heads ||
			p.Electorate.TotalWeight != p.Total {
			t.Fatalf("%s: %+v", path, p)
		}
	}
	if ask(t, srv, "votes/CNOPE/proposals/0", "", nil) != 404 {
		t.Fatal("an unknown votes contract is a 404")
	}
}

func charterAs(t *testing.T, srv *httptest.Server, auth string) (
	map[string]document.Section, int,
) {
	t.Helper()
	var d document.Document
	code := ask(t, srv, dc+"charter", auth, &d)
	m := map[string]document.Section{}
	for _, s := range d.Sections {
		m[s.ID] = s
	}
	return m, code
}

func TestTheCharterShowsEachCallerOnlyWhatTheyMayRead(t *testing.T) {
	_, srv := demo(t, &api.Access{})
	granted := func(m map[string]document.Section) string {
		var ids []string
		for _, id := range []string{"purpose", "fees", "agents"} {
			if m[id].Access == "granted" {
				ids = append(ids, id)
			}
		}
		return strings.Join(ids, ",")
	}
	for name, c := range map[string]struct{ auth, want string }{
		"anonymous": {"", "purpose"},
		"stranger":  {"Demo " + fake.Address(5), "purpose"},
		"member":    {"Demo " + fake.Address(1), "purpose,fees"},
		// account 2 holds the operator role by decision, not the agent's
		"operator": {"Demo " + fake.Address(2), "purpose,fees"},
	} {
		m, code := charterAs(t, srv, c.auth)
		if code != 200 || granted(m) != c.want {
			t.Errorf("%s: %d granted %q", name, code, granted(m))
		}
		for id, s := range m {
			if s.Hash == "" || s.Title == "" ||
				(s.Access == "denied") != (s.Content == nil) {
				t.Errorf("%s: section %s: %+v", name, id, s)
			}
		}
	}
}

func TestOnlyAWeightGivingRoleOpensARoleSection(t *testing.T) {
	chain, srv := demo(t, &api.Access{})
	fingerprint := chain.Document(1,
		document.Source{ID: "ops", Visibility: "role:operator",
			Title: "Operators", Content: []byte("Keep it running.")})
	// a proposal whose text is that document
	r := &rig{t: t, chain: chain, srv: srv}
	now := chain.Now()
	post := func(req api.Request) int {
		var p api.Prepared
		if c := r.post(dc+"tx/prepare", req, &p); c != 200 {
			return c
		}
		return r.post(dc+"tx/relay",
			api.Signed{Account: req.Account, Call: p.Call}, nil)
	}
	if c := post(api.Request{Account: fake.Address(1), Do: "propose",
		Kind: "rule", Fingerprint: fingerprint,
		Items: []string{fp("c")}, Opens: &now,
		Ends: now + 3*day}); c != 200 {
		t.Fatalf("propose: %d", c)
	}
	var n struct{ Count int }
	ask(t, srv, dc+"proposals", "", &n)
	path := dc + "proposals/" + string(rune('0'+n.Count-1)) + "/text"
	see := func(auth string) string {
		var d document.Document
		ask(t, srv, path, auth, &d)
		if len(d.Sections) != 1 {
			t.Fatalf("%+v", d)
		}
		return d.Sections[0].Access
	}
	if see("") != "denied" || see("Demo "+fake.Address(1)) != "denied" {
		t.Fatal("a stranger or a plain member read an operators' section")
	}
	if see("Demo "+fake.Address(2)) != "granted" {
		t.Fatal("the operator could not read it")
	}
}

func TestABadProofIsRefusedAndNotTakenForAStranger(t *testing.T) {
	_, srv := demo(t, &api.Access{})
	for _, auth := range []string{"Basic abc", "Member abc", "Demo"} {
		if c := ask(t, srv, dc+"charter", auth, nil); c != 401 {
			t.Errorf("%q: %d", auth, c)
		}
	}
}

// signer is a Prover that accepts a call only if it is the call a member
// would have signed for the fingerprint they were given.
type signer struct {
	accept bool
	seen   []api.Signed
}

func (s *signer) Allow(_ context.Context, sg api.Signed) error {
	s.seen = append(s.seen, sg)
	if !s.accept {
		return errors.New("the network does not accept it")
	}
	return nil
}

func TestAProofIsMadeForThisClanAndAccountAndExpires(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	pv := &signer{accept: true}
	acc := &api.Access{Secret: []byte("secret"), Prove: pv,
		Now: func() time.Time { return now }}
	chain, srv := demo(t, acc)
	r := &rig{t: t, chain: chain, srv: srv}
	member := fake.Address(1)
	var p api.Prepared
	if c := r.post(dc+"tx/prepare",
		api.Request{Account: member, Do: "read"}, &p); c != 200 ||
		p.Call.Function != "prove" || p.Call.Contract != fake.DemoClan ||
		p.Expires != now.Add(10*time.Minute).Unix() ||
		!strings.Contains(p.Words, "Nothing is recorded") {
		t.Fatalf("%d %+v", c, p)
	}
	// a stranger is not offered a proof
	if c := r.post(dc+"tx/prepare",
		api.Request{Account: fake.Address(5), Do: "read"}, nil); c != 422 {
		t.Fatalf("stranger: %d", c)
	}
	header := api.ProofHeader(member, p.Expires, "xdr", "sig")
	m, code := charterAs(t, srv, header)
	if code != 200 || m["fees"].Access != "granted" {
		t.Fatalf("%d %+v", code, m["fees"])
	}
	if len(pv.seen) != 1 || pv.seen[0].Account != member ||
		pv.seen[0].Call.Args[1] != p.Call.Args[1] {
		t.Fatalf("the network was asked about another call: %+v", pv.seen)
	}
	// the same proof for another account: the call it asks the network to
	// run is a different one, so what the member signed does not match
	other := api.ProofHeader(fake.Address(2), p.Expires, "xdr", "sig")
	charterAs(t, srv, other)
	last := pv.seen[len(pv.seen)-1]
	if last.Call.Args[1] == p.Call.Args[1] {
		t.Fatal("two accounts share one fingerprint")
	}
	// expired, and too far ahead
	now = now.Add(11 * time.Minute)
	if _, code := charterAs(t, srv, header); code != 401 {
		t.Fatalf("expired: %d", code)
	}
	now = now.Add(-11 * time.Minute)
	far := api.ProofHeader(member, p.Expires+3600, "xdr", "sig")
	if _, code := charterAs(t, srv, far); code != 401 {
		t.Fatalf("far ahead: %d", code)
	}
	// the network refuses: nothing is shown
	pv.accept = false
	if _, code := charterAs(t, srv, header); code != 401 {
		t.Fatalf("refused: %d", code)
	}
	// with a real prover the demo's "claim" header is not accepted
	if c := ask(t, srv, dc+"charter", "Demo "+member, nil); c != 401 {
		t.Fatalf("a claimed account with a real prover: %d", c)
	}
}
