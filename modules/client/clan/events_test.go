package clan_test

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/interlinked-project/clan/modules/client/clan"
)

type fixture struct {
	After  string   `json:"after"`
	Topics []string `json:"topics"`
	Value  string   `json:"value"`
}

// The events are the ones the contracts themselves emitted in the clan's
// own test (src/test.rs, events_fixture), written to testdata. The file
// also holds the votes contract's events, which are not ours.
func TestTheContractsOwnEventsAreRead(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/events.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []fixture
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]clan.Event{}
	others := 0
	for _, f := range list {
		e, err := clan.DecodeEvent(f.Topics, f.Value)
		if errors.Is(err, clan.ErrNotOurs) {
			others++
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", f.After, err)
		}
		got[e.Kind+"/"+f.After] = e
	}
	if others == 0 {
		t.Fatal("the votes events should have been set aside")
	}
	inv := got["invited/invite"]
	if inv.Invitee == "" || inv.Sponsor == "" || inv.Invitee == inv.Sponsor {
		t.Fatalf("invited: %+v", inv)
	}
	j := got["joined/accept"]
	if j.Member != inv.Invitee || j.Sponsor != inv.Sponsor {
		t.Fatalf("joined: %+v", j)
	}
	if r := got["roles/declare"]; r.Member != j.Member ||
		r.Roles != clan.PartnerBit {
		t.Fatalf("roles: %+v", r)
	}
	if l := got["left/leave"]; l.Member != j.Member || l.Removed {
		t.Fatalf("left: %+v", l)
	}
	if w := got["withdrawn/withdraw"]; w.Invitee == "" || w.Sponsor == "" {
		t.Fatalf("withdrawn: %+v", w)
	}
	if a := got["applied/apply"]; a.Kind != "applied" {
		t.Fatalf("applied: %+v", a)
	}
	c := got["charter/charter"]
	if c.Version != 2 || len(c.Fingerprint) != 64 {
		t.Fatalf("charter: %+v", c)
	}
}
