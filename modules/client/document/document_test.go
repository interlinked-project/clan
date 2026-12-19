package document

import (
	"context"
	"testing"
)

type store map[string][]byte

func (s store) Get(_ context.Context, fp string) ([]byte, bool, error) {
	b, ok := s[fp]
	return b, ok, nil
}

func build(t *testing.T) (string, store) {
	t.Helper()
	fp, files, err := Build(1, []Source{
		{"purpose", Public, "Purpose", []byte("We keep a clan.")},
		{"fees", Members, "Fees", []byte("Two percent.")},
		{"agents", "role:agent", "Agent terms", []byte("Agents get 3.")},
	})
	if err != nil {
		t.Fatal(err)
	}
	return fp, store(files)
}

func sections(d Document) map[string]Section {
	m := map[string]Section{}
	for _, s := range d.Sections {
		m[s.ID] = s
	}
	return m
}

func TestEachCallerSeesOnlyTheSectionsTheyMayRead(t *testing.T) {
	fp, st := build(t)
	ctx := context.Background()
	for name, c := range map[string]struct {
		who  Caller
		want map[string]bool
	}{
		"stranger": {Caller{}, map[string]bool{"purpose": true}},
		"member": {Caller{Account: "G", Member: true},
			map[string]bool{"purpose": true, "fees": true}},
		"agent": {Caller{Account: "G", Member: true, Standing: "agent"},
			map[string]bool{"purpose": true, "fees": true, "agents": true}},
		"partner": {Caller{Account: "G", Member: true, Standing: "partner"},
			map[string]bool{"purpose": true, "fees": true}},
		// a role no decision gave is no role: a non-member with a claim
		"claim": {Caller{Standing: "agent"},
			map[string]bool{"purpose": true}},
	} {
		d, err := Load(ctx, st, fp, c.who)
		if err != nil || d.State != "ok" || len(d.Sections) != 3 {
			t.Fatalf("%s: %+v %v", name, d, err)
		}
		for id, s := range sections(d) {
			if s.Hash == "" {
				t.Errorf("%s: %s hides its hash", name, id)
			}
			if got := s.Access == "granted"; got != c.want[id] {
				t.Errorf("%s: %s granted=%v", name, id, got)
			}
			if (s.Content != nil) != c.want[id] {
				t.Errorf("%s: %s content=%v", name, id, s.Content)
			}
		}
	}
}

func TestADeniedSectionIsNotEvenFetched(t *testing.T) {
	fp, st := build(t)
	seen := map[string]bool{}
	spy := spyStore{st, seen}
	if _, err := Load(context.Background(), spy, fp, Caller{}); err != nil {
		t.Fatal(err)
	}
	d, _ := Load(context.Background(), st, fp, Caller{})
	for _, s := range d.Sections {
		if s.Access == "denied" && seen[s.Hash] {
			t.Fatalf("%s was read for a stranger", s.ID)
		}
	}
}

type spyStore struct {
	store
	seen map[string]bool
}

func (s spyStore) Get(ctx context.Context, fp string) ([]byte, bool, error) {
	s.seen[fp] = true
	return s.store.Get(ctx, fp)
}

func TestTheFingerprintCoversEverySectionEvenHiddenOnes(t *testing.T) {
	fp, _ := build(t)
	// change a section the stranger cannot read: the fingerprint moves
	other, _, _ := Build(1, []Source{
		{"purpose", Public, "Purpose", []byte("We keep a clan.")},
		{"fees", Members, "Fees", []byte("Ten percent.")},
		{"agents", "role:agent", "Agent terms", []byte("Agents get 3.")},
	})
	if other == fp {
		t.Fatal("a changed hidden section left the fingerprint as it was")
	}
}

func TestWhatStoreGivesBackIsCheckedAgainstItsHash(t *testing.T) {
	fp, st := build(t)
	d, _ := Load(context.Background(), st, fp, Caller{})
	hash := sections(d)["purpose"].Hash
	st[hash] = []byte("something else")
	d, _ = Load(context.Background(), st, fp, Caller{})
	if s := sections(d)["purpose"]; s.State != "mismatch" || s.Content != nil {
		t.Fatalf("%+v", s)
	}
	delete(st, hash)
	d, _ = Load(context.Background(), st, fp, Caller{})
	if s := sections(d)["purpose"]; s.State != "missing" || s.Content != nil {
		t.Fatalf("%+v", s)
	}
	st[fp] = []byte("not the skeleton")
	d, _ = Load(context.Background(), st, fp, Caller{})
	if d.State != "mismatch" {
		t.Fatalf("%+v", d)
	}
	delete(st, fp)
	d, _ = Load(context.Background(), st, fp, Caller{})
	if d.State != "missing" {
		t.Fatalf("%+v", d)
	}
}

func TestAPlainFileReadsAsOnePublicSection(t *testing.T) {
	b := []byte("# Fix the roof\nWith tiles.")
	st := store{sum(b): b}
	d, err := Load(context.Background(), st, sum(b), Caller{})
	if err != nil || d.State != "ok" || len(d.Sections) != 1 ||
		d.Title() != "Fix the roof" ||
		*d.Sections[0].Content != string(b) {
		t.Fatalf("%+v %v", d, err)
	}
}
