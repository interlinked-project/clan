package api_test

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

const day = 24 * 3600

// publish keeps a text through the API and returns its fingerprint.
func (r *rig) publish(text string) string {
	r.t.Helper()
	resp, err := http.Post(r.srv.URL+base+"texts", "text/plain",
		strings.NewReader(text))
	if err != nil || resp.StatusCode != 201 {
		r.t.Fatalf("publish: %v %v", err, resp)
	}
	var out struct{ Fingerprint string }
	_ = jsonDecode(resp, &out)
	return out.Fingerprint
}

func TestPublishingAndReadingATextBack(t *testing.T) {
	r := newRig(t, 4)
	fingerprint := r.publish("# Build the shed\nWith the roof.")
	if !votes.Check(fingerprint, []byte("# Build the shed\nWith the roof.")) {
		t.Fatal("the fingerprint is the SHA-256 of the bytes")
	}
	var c votes.Content
	if r.get("texts/"+fingerprint, &c) != 200 || c.Encoding != "utf8" ||
		!strings.HasPrefix(c.Data, "# Build") {
		t.Fatalf("read back: %+v", c)
	}
	if r.get("texts/"+fp("e"), nil) != 404 {
		t.Fatal("an unknown fingerprint is a 404")
	}
	big := bytes.NewReader(make([]byte, api.MaxText+1))
	resp, _ := http.Post(r.srv.URL+base+"texts", "text/plain", big)
	if resp.StatusCode != 413 {
		t.Fatalf("too large: %d", resp.StatusCode)
	}
	resp, _ = http.Post(r.srv.URL+base+"texts", "text/plain", nil)
	if resp.StatusCode != 400 {
		t.Fatalf("empty: %d", resp.StatusCode)
	}
}

func TestAProposalMadeFromAPageCanBeRead(t *testing.T) {
	r := newRig(t, 4)
	text := r.publish("Which task first?")
	a, b := r.publish("# Fix the roof"), r.publish("# Paint the door")
	now := r.chain.Now()
	if c := r.do(api.Request{Account: r.who[0], Do: "propose",
		Kind: "order", Fingerprint: text, Items: []string{a, b},
		Opens: &now, Ends: now + 3*day}); c != 200 {
		t.Fatalf("propose: %d", c)
	}
	var info votes.Content
	r.get("votes/"+votesID+"/proposals/0/info", &info)
	if info.Data != "Which task first?" {
		t.Fatalf("text: %+v", info)
	}
	var out struct {
		Items []struct {
			Index        int
			State, Title string
			Content      *votes.Content
			Fingerprint  string
		}
	}
	r.get("votes/"+votesID+"/proposals/0/items", &out)
	if len(out.Items) != 2 || out.Items[0].Title != "Fix the roof" ||
		out.Items[1].Title != "Paint the door" ||
		out.Items[1].State != "ok" || out.Items[1].Fingerprint != b {
		t.Fatalf("items: %+v", out.Items)
	}
}

func TestTheCharterAndOpenInvitations(t *testing.T) {
	r := newRig(t, 5)
	var ch struct {
		Version     int
		Fingerprint string
		State       string
		Content     *votes.Content
	}
	if r.get("clan/"+clanID+"/charter", &ch) != 200 || ch.State != "ok" ||
		ch.Content == nil || ch.Content.Data != "The charter." ||
		ch.Version != 1 {
		t.Fatalf("charter: %+v", ch)
	}
	type inv struct{ Invitee, Sponsor string }
	var list struct{ Invitations []inv }
	r.get("clan/"+clanID+"/invitations", &list)
	if len(list.Invitations) != 0 {
		t.Fatalf("none yet: %+v", list)
	}
	if c := r.do(api.Request{Account: r.who[0], Do: "invite",
		Invitee: r.who[3]}); c != 200 {
		t.Fatalf("invite: %d", c)
	}
	r.get("clan/"+clanID+"/invitations", &list)
	if len(list.Invitations) != 1 || list.Invitations[0].Invitee != r.who[3] ||
		list.Invitations[0].Sponsor != r.who[0] {
		t.Fatalf("open: %+v", list)
	}
	if c := r.do(api.Request{Account: r.who[3], Do: "accept",
		Version: 1}); c != 200 {
		t.Fatalf("accept: %d", c)
	}
	r.get("clan/"+clanID+"/invitations", &list)
	if len(list.Invitations) != 0 {
		t.Fatalf("accepted is no longer open: %+v", list)
	}
}

func TestWhoSealedAndWhatWasRevealed(t *testing.T) {
	r := newRig(t, 4)
	now := r.chain.Now()
	if c := r.do(api.Request{Account: r.who[0], Do: "propose",
		Kind: "rule", Fingerprint: fp("a"), Items: []string{fp("c")},
		Opens: &now, Ends: now + 3*day}); c != 200 {
		t.Fatalf("propose: %d", c)
	}
	var salt [32]byte
	h, _ := votes.BallotHash(0, r.who[0], []int32{50}, salt)
	r.do(api.Request{Account: r.who[0], Do: "commit", ID: 0,
		Hash: hex.EncodeToString(h[:])})
	h2, _ := votes.BallotHash(0, r.who[1], nil, salt)
	r.do(api.Request{Account: r.who[1], Do: "commit", ID: 0,
		Hash: hex.EncodeToString(h2[:])})
	var out struct{ Ballots []votes.BallotInfo }
	r.get("votes/"+votesID+"/proposals/0/ballots", &out)
	if len(out.Ballots) != 2 || out.Ballots[0].Account != r.who[0] ||
		out.Ballots[0].Revealed || out.Ballots[0].Amounts != nil {
		t.Fatalf("sealed: %+v", out.Ballots)
	}
	r.chain.Advance(3 * day)
	s := hex.EncodeToString(salt[:])
	r.do(api.Request{Account: r.who[0], Do: "reveal", ID: 0,
		Amounts: []int32{50}, Salt: s})
	r.do(api.Request{Account: r.who[1], Do: "reveal", ID: 0, Salt: s})
	r.get("votes/"+votesID+"/proposals/0/ballots", &out)
	if !out.Ballots[0].Revealed || out.Ballots[0].Amounts[0] != 50 ||
		!out.Ballots[1].Revealed || out.Ballots[1].Amounts == nil ||
		len(out.Ballots[1].Amounts) != 0 {
		t.Fatalf("revealed: %+v", out.Ballots)
	}
	if r.get("votes/"+votesID+"/proposals/9/ballots", nil) != 404 {
		t.Fatal("no such proposal is a 404")
	}
}

// The shapes the examples file shows for roles and for carrying out a
// decision.
func TestRoleAndApplyShapes(t *testing.T) {
	r := newRig(t, 4)
	for _, c := range []struct {
		req   api.Request
		fn    string
		words string
	}{
		{api.Request{Account: r.who[0], Do: "declare", Role: "agent"},
			"declare", "Say that you are an agent."},
		{api.Request{Account: r.who[0], Do: "drop_role", Role: "agent"},
			"drop_role", "Stop being an agent."},
		{api.Request{Account: r.who[0], Do: "apply", ID: 0,
			Action: &api.Action{
				Type: "grant_role", Role: "operator", Who: r.who[1]}},
			"apply", "Carry out"},
		{api.Request{Account: r.who[0], Do: "apply", ID: 1,
			Action: &api.Action{Type: "set_role_weight", Role: "partner",
				Weight: 8}},
			"apply", "weigh 8"},
		{api.Request{Account: r.who[0], Do: "apply", ID: 1,
			Action: &api.Action{Type: "revoke_role", Role: "agent",
				Who: r.who[1]}},
			"apply", "take the agent role"},
	} {
		var p api.Prepared
		if r.post("tx/prepare", c.req, &p) != 200 ||
			p.Call.Function != c.fn ||
			!strings.Contains(p.Words, c.words) {
			t.Fatalf("%s: %+v", c.fn, p)
		}
	}
}

func TestWeightActionsAreCheckedBeforeSigning(t *testing.T) {
	r := newRig(t, 4)
	for _, a := range []api.Action{
		{Type: "set_role_weight", Role: "partner", Weight: 0},
		{Type: "set_role_weight", Role: "partner", Weight: 101},
		{Type: "set_role_weight", Role: "king", Weight: 5},
		{Type: "grant_role", Role: "king", Who: r.who[1]},
		{Type: "set_bonus", Weight: 2},
	} {
		a := a
		req := api.Request{Account: r.who[0], Do: "apply", ID: 0, Action: &a}
		if c := r.post("tx/prepare", req, nil); c != 422 {
			t.Fatalf("%+v: %d", a, c)
		}
	}
}
