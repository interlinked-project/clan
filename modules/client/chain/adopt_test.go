package chain

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/rpc"
)

// operator makes a copy that has taken in the story, and serves it.
func operator(t *testing.T, e *events, keep func(rpc.Event) bool) (
	*Copy, string,
) {
	t.Helper()
	c, err := NewCopy(filepath.Join(t.TempDir(), "copy.db"), e.clan,
		e.votes, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	for _, ev := range e.list {
		if keep != nil && !keep(ev) {
			continue
		}
		if err := c.Apply(ev); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/copy/", http.StripPrefix("/api/v1/copy", Share(c)))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return c, srv.URL
}

func TestACopyIsTakenFromAnotherOperator(t *testing.T) {
	e, who := story(t)
	a, urlA := operator(t, e, nil)
	_, urlB := operator(t, e, nil)
	path := filepath.Join(t.TempDir(), "mine.db")
	// an old copy with a gap is there; it is kept aside
	old, _ := NewCopy(path, e.clan, e.votes, 100)
	old.Close()
	checked := false
	n, err := Adopt(context.Background(), path, e.clan, e.votes, 100,
		[]string{urlA, urlB}, func(_ context.Context, c *Copy) error {
			checked = true
			return nil
		})
	if err != nil || n != len(e.list) || !checked {
		t.Fatalf("%d %v %v", n, err, checked)
	}
	if _, err := os.Stat(path + ".before-adopt"); err != nil {
		t.Error("the old copy was not kept aside")
	}
	c, err := NewCopy(path, e.clan, e.votes, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	m, _ := c.Members(ctx)
	if !slices.Equal(m, []string{who[0], who[1]}) {
		t.Fatalf("members %v", m)
	}
	da, _, _ := a.Digest(ctx, "")
	dc, last, _ := c.Digest(ctx, "")
	if da != dc || last == "" {
		t.Fatal("the copies differ")
	}
	// it carries on from the last event
	var cursor string
	_ = c.db.QueryRow(`select v from meta where k='cursor'`).Scan(&cursor)
	if cursor == "" {
		t.Fatal("no cursor to carry on from")
	}
	nn, _, _ := c.Since(ctx, "", 100)
	if len(nn) != 8 {
		t.Fatalf("notices %d", len(nn))
	}
}

func TestACopyThatOthersDoNotHoldIsRefused(t *testing.T) {
	e, _ := story(t)
	_, good := operator(t, e, nil)
	// a peer that leaves one event out, as a forger might
	_, forged := operator(t, e, func(ev rpc.Event) bool {
		return ev.ID != e.list[3].ID
	})
	path := filepath.Join(t.TempDir(), "mine.db")
	old, _ := NewCopy(path, e.clan, e.votes, 100)
	old.Close()
	before, _ := os.ReadFile(path)
	if _, err := Adopt(context.Background(), path, e.clan, e.votes, 100,
		[]string{good, forged}, nil); err == nil {
		t.Fatal("a history others do not hold was taken")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("the old copy was changed")
	}
	if _, err := os.Stat(path + ".adopt"); err == nil {
		t.Error("a half-made copy was left")
	}
	// the other way round: the first is the forged one
	if _, err := Adopt(context.Background(), path, e.clan, e.votes, 100,
		[]string{forged, good}, nil); err == nil {
		t.Fatal("a forged history was taken")
	}
}

func TestACopyThatFailsTheCheckIsRefused(t *testing.T) {
	e, _ := story(t)
	_, u := operator(t, e, nil)
	path := filepath.Join(t.TempDir(), "mine.db")
	_, err := Adopt(context.Background(), path, e.clan, e.votes, 100,
		[]string{u}, func(context.Context, *Copy) error {
			return errors.New("two members too many")
		})
	if err == nil {
		t.Fatal("a copy that does not match the ledger was taken")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a copy that failed the check was put in place")
	}
}

func TestAPeerOfOtherContractsOrOutOfOrderIsRefused(t *testing.T) {
	e, _ := story(t)
	_, u := operator(t, e, nil)
	path := filepath.Join(t.TempDir(), "mine.db")
	if _, err := Adopt(context.Background(), path, contract(9), e.votes,
		100, []string{u}, nil); err == nil {
		t.Error("a peer of other contracts was used")
	}
	disorder := httptest.NewServer(http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		list := []rpc.Event{e.list[1], e.list[0]}
		sayJSON(w, map[string]any{"clan": e.clan, "votes": e.votes,
			"events": list})
	}))
	defer disorder.Close()
	if _, err := Adopt(context.Background(), path, e.clan, e.votes, 100,
		[]string{disorder.URL}, nil); err == nil {
		t.Error("events out of order were taken")
	}
}

func TestAnEventTakenTwiceCountsOnce(t *testing.T) {
	e, _ := story(t)
	c, _ := operator(t, e, nil)
	for _, ev := range e.list {
		if err := c.Apply(ev); err != nil {
			t.Fatal(err)
		}
	}
	n, _, _ := c.Since(context.Background(), "", 100)
	if len(n) != 8 {
		t.Fatalf("%d notices after taking every event twice", len(n))
	}
}

type ledger struct {
	members int
	known   map[string]bool
	ballots map[string]string // "id/who" to the fingerprint
	count   int
}

func (l ledger) Info(context.Context) (clan.Info, error) {
	return clan.Info{Members: l.members}, nil
}
func (l ledger) Member(_ context.Context, who string) (clan.Member, bool,
	error) {
	return clan.Member{}, l.known[who], nil
}
func (l ledger) Count(context.Context) (int, error) { return l.count, nil }
func (l ledger) Ballot(_ context.Context, id int, who string) (string,
	bool, error) {
	h, ok := l.ballots[string(rune('0'+id))+"/"+who]
	return h, ok, nil
}

func TestACopyIsComparedWithTheLedger(t *testing.T) {
	e, who := story(t)
	c, _ := operator(t, e, nil)
	ctx := context.Background()
	bs, _ := c.Ballots(ctx, 0)
	right := ledger{members: 2, count: 1,
		known: map[string]bool{who[0]: true, who[1]: true},
		ballots: map[string]string{"0/" + who[0]: bs[0].Hash,
			"0/" + who[1]: bs[1].Hash}}
	if err := Verify(ctx, c, right); err != nil {
		t.Fatal(err)
	}
	wrong := map[string]func(l *ledger){
		"a member too many": func(l *ledger) { l.members = 3 },
		"not a member there": func(l *ledger) {
			l.known = map[string]bool{who[0]: true}
		},
		"another fingerprint": func(l *ledger) {
			l.ballots = map[string]string{"0/" + who[0]: "ff",
				"0/" + who[1]: bs[1].Hash}
		},
		"a ballot the copy lacks": func(l *ledger) {
			l.ballots = map[string]string{"0/" + who[0]: bs[0].Hash,
				"0/" + who[1]: bs[1].Hash, "1/" + who[0]: "aa"}
			l.count = 2
		},
	}
	for name, change := range wrong {
		l := right
		change(&l)
		if err := Verify(ctx, c, l); err == nil {
			t.Errorf("%s was not found", name)
		}
	}
}
