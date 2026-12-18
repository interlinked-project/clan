package votes_test

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

type fixture struct {
	After  string   `json:"after"`
	Topics []string `json:"topics"`
	Value  string   `json:"value"`
}

// The events are the ones the contract itself emitted in its own test
// (src/test.rs, events_fixture), written to testdata.
func TestTheContractsOwnEventsAreRead(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/events.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []fixture
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]votes.Event{}
	for _, f := range list {
		e, err := votes.DecodeEvent(f.Topics, f.Value)
		if err != nil {
			t.Fatalf("%s: %v", f.After, err)
		}
		got[f.After] = e
	}
	p := got["propose"]
	if p.Kind != "proposed" || p.ID != 0 || p.ProposalOf != "rule" ||
		p.Opens != 1000 || p.Ends != 1000+3*24*3600 ||
		p.RevealEnds != p.Ends+24*3600 {
		t.Fatalf("proposed: %+v", p)
	}
	c := got["commit"]
	if c.Kind != "committed" || c.ID != 0 || c.Member == "" ||
		len(c.Hash) != 64 {
		t.Fatalf("committed: %+v", c)
	}
	r := got["reveal"]
	if r.Kind != "revealed" || r.Member != c.Member ||
		len(r.Amounts) != 1 || r.Amounts[0] != 50 {
		t.Fatalf("revealed: %+v", r)
	}
	if f := got["finish"]; f.Kind != "counted" || f.ID != 0 || f.Passed {
		t.Fatalf("counted: %+v", f)
	}
}

func TestAnotherContractsEventIsNotOurs(t *testing.T) {
	// a symbol topic "joined" (a clan event) and an empty map
	topics := []string{"AAAADwAAAAZqb2luZWQAAA=="}
	_, err := votes.DecodeEvent(topics, "AAAAEQAAAAA=")
	if !errors.Is(err, votes.ErrNotOurs) {
		t.Fatalf("got %v", err)
	}
	if _, err := votes.DecodeEvent(nil, "AAAAAQ=="); !errors.Is(
		err, votes.ErrNotOurs) {
		t.Fatalf("no topics: %v", err)
	}
}
