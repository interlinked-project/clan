package votes_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/interlinked-project/clan/votes/modules/client/votes"
	handler "github.com/interlinked-project/clan/votes/modules/handler/votes"
)

type ledger struct{ text string }

func (ledger) Count(context.Context) (int, error) { return 1, nil }

func (l ledger) Proposal(_ context.Context, id int) (votes.Proposal, error) {
	if id != 0 {
		return votes.Proposal{}, votes.ErrNotFound
	}
	sum := sha256.Sum256([]byte(l.text))
	return votes.Proposal{
		ID: 0, Kind: "rule", Fingerprint: hex.EncodeToString(sum[:]),
		Status: votes.Voting, Items: []string{hex.EncodeToString(sum[:])},
		Scores: []int64{},
	}, nil
}

func (ledger) Ballots(context.Context, int) ([]votes.BallotInfo, error) {
	return []votes.BallotInfo{
		{Account: "GA", Hash: "ab"},
		{Account: "GB", Hash: "cd", Revealed: true, Amounts: []int32{50}},
	}, nil
}

func (ledger) Ballot(context.Context, int, string) (string, bool, error) {
	return "ab", true, nil
}

type texts map[string]string

func (t texts) Get(_ context.Context, fp string) ([]byte, bool, error) {
	s, ok := t[fp]
	return []byte(s), ok, nil
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func TestReadsAndMistakes(t *testing.T) {
	l := ledger{"the text"}
	p, _ := l.Proposal(context.Background(), 0)
	h := handler.Handler(l, texts{p.Fingerprint: "the text"})

	var got struct{ Count int }
	w := get(t, h, "/proposals")
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 200 || got.Count != 1 {
		t.Fatalf("count: %d %s", w.Code, w.Body)
	}
	if get(t, h, "/proposals/0").Code != 200 {
		t.Fatal("proposal")
	}
	if get(t, h, "/proposals/5").Code != 404 {
		t.Fatal("no such proposal is a 404")
	}
	if get(t, h, "/proposals/x").Code != 400 {
		t.Fatal("a bad number is a 400")
	}
	w = get(t, h, "/proposals/0")
	if !strings.Contains(w.Body.String(), `"electorate":{"members":`) {
		t.Fatalf("a proposal says who could vote: %q", w.Body)
	}
	// the clan's own text route is not this block's: see package api
	if get(t, h, "/proposals/0/info").Code != 404 {
		t.Fatal("/info is gone")
	}
	if get(t, h, "/proposals/0/ballot/GABC").Code != 200 {
		t.Fatal("ballot")
	}
}

func TestATextThatDoesNotMatchItsFingerprintIsNotServed(t *testing.T) {
	l := ledger{"the text"}
	p, _ := l.Proposal(context.Background(), 0)
	h := handler.Handler(l, texts{p.Fingerprint: "another text"})
	w := get(t, h, "/proposals/0/items")
	if w.Code != 200 || !strings.Contains(w.Body.String(),
		`"state":"mismatch"`) || strings.Contains(w.Body.String(),
		"another text") {
		t.Fatalf("a swapped text must not be served: %d %s", w.Code, w.Body)
	}
	h = handler.Handler(l, texts{})
	w = get(t, h, "/proposals/0/items")
	if w.Code != 200 || !strings.Contains(w.Body.String(),
		`"state":"missing"`) {
		t.Fatalf("a missing text is said to be missing: %d %s", w.Code, w.Body)
	}
}

// five proposals; even numbers are voting, odd ones revealing
type many struct{ ledger }

func (many) Count(context.Context) (int, error) { return 5, nil }

func (many) Proposal(_ context.Context, id int) (votes.Proposal, error) {
	st := votes.Voting
	if id%2 == 1 {
		st = votes.Revealing
	}
	if id == 4 {
		st = votes.Scheduled
	}
	return votes.Proposal{
		ID: id, Kind: "rule", Status: st, Opens: int64(id * 10),
		Ends: int64(id*10 + 5), RevealEnds: int64(id*10 + 8),
	}, nil
}

type page struct {
	Count     int
	Proposals []struct {
		ID  int
		Due int64
	}
}

func list(t *testing.T, h http.Handler, q string) page {
	t.Helper()
	var p page
	w := get(t, h, "/proposals"+q)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		t.Fatalf("list %q: %d %s", q, w.Code, w.Body)
	}
	return p
}

func TestTheListIsNewestFirstAndInTime(t *testing.T) {
	h := handler.Handler(many{}, texts{})
	p := list(t, h, "?limit=2")
	if p.Count != 5 || len(p.Proposals) != 2 ||
		p.Proposals[0].ID != 4 || p.Proposals[1].ID != 3 {
		t.Fatalf("first page: %+v", p)
	}
	// voting is due at its end, revealing at the end of revealing
	// (4 is scheduled: due when it opens)
	if p.Proposals[0].Due != 40 || p.Proposals[1].Due != 38 {
		t.Fatalf("due: %+v", p.Proposals)
	}
	p = list(t, h, "?limit=2&before=3")
	if len(p.Proposals) != 2 || p.Proposals[0].ID != 2 {
		t.Fatalf("next page: %+v", p)
	}
	p = list(t, h, "?status=revealing")
	if len(p.Proposals) != 2 || p.Proposals[0].ID != 3 {
		t.Fatalf("by status: %+v", p)
	}
	if get(t, h, "/proposals?limit=0").Code != 400 {
		t.Fatal("a bad limit is a 400")
	}
}

func TestBallotsAndItems(t *testing.T) {
	l := ledger{"the text"}
	p, _ := l.Proposal(context.Background(), 0)
	h := handler.Handler(l, texts{})
	w := get(t, h, "/proposals/0/ballots")
	var b struct{ Ballots []votes.BallotInfo }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &b) != nil ||
		len(b.Ballots) != 2 || b.Ballots[0].Amounts != nil ||
		b.Ballots[1].Amounts[0] != 50 {
		t.Fatalf("ballots: %d %s", w.Code, w.Body)
	}
	for _, c := range []struct{ stored, want string }{
		{"", `"state":"missing"`},
		{"another", `"state":"mismatch"`},
		{"the text", `"state":"ok","title":"the text"`},
	} {
		m := texts{}
		if c.stored != "" {
			m[p.Fingerprint] = c.stored
		}
		w := get(t, handler.Handler(l, m), "/proposals/0/items")
		if w.Code != 200 || !strings.Contains(w.Body.String(), c.want) {
			t.Fatalf("items %q: %d %s", c.stored, w.Code, w.Body)
		}
	}
}

func TestTitleAndWrap(t *testing.T) {
	if got := votes.Title([]byte("\n\n## Build it\nbody")); got != "Build it" {
		t.Fatalf("title: %q", got)
	}
	if votes.Title([]byte{0xff, 0xfe}) != "" {
		t.Fatal("no title for bytes")
	}
	if c := votes.Wrap([]byte("plain")); c.Encoding != "utf8" {
		t.Fatalf("wrap: %+v", c)
	}
	png := []byte("\x89PNG\r\n\x1a\n....")
	if c := votes.Wrap(png); c.Encoding != "base64" ||
		c.Type != "image/png" {
		t.Fatalf("wrap png: %+v", c)
	}
}
