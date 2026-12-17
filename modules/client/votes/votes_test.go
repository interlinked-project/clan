package votes

import (
	"encoding/hex"
	"testing"
)

// The same vectors the contract's own test holds.
const member = "GAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAWHF"

const (
	ballotWant = "af86602c229dc2efb8ef2bf4028ca430" +
		"0740c46dd964337924405d185fdd2f2a"
	orderWant = "5dce2fe3acebbc3e1baac9dc14055323" +
		"e291a7b926f693cf51670aa88531da03"
)

func TestBallotHashMatchesTheContract(t *testing.T) {
	var salt [32]byte
	for i := range salt {
		salt[i] = 9
	}
	got, err := BallotHash(7, member, []int32{100, -50, 0}, salt)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(got[:]) != ballotWant {
		t.Fatalf("ballot hash %x, want %s", got, ballotWant)
	}
}

func TestOrderHashMatchesTheContract(t *testing.T) {
	got, err := OrderHash([]uint32{2, 0, 1})
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(got[:]) != orderWant {
		t.Fatalf("order hash %x, want %s", got, orderWant)
	}
}

func TestAnotherBallotHasAnotherHash(t *testing.T) {
	var salt [32]byte
	a, _ := BallotHash(7, member, []int32{100}, salt)
	b, _ := BallotHash(7, member, []int32{-100}, salt)
	c, _ := BallotHash(8, member, []int32{100}, salt)
	if a == b || a == c {
		t.Fatal("different ballots must not share a fingerprint")
	}
}

func TestSpendingLimit(t *testing.T) {
	if !Within([]int32{60, -40}, 1) || Within([]int32{60, -60}, 1) {
		t.Fatal("a weight of 1 may spend exactly 100")
	}
	if !Within(nil, 1) || !Within([]int32{200}, 2) {
		t.Fatal("abstaining and a full budget are allowed")
	}
}

func TestCheckComparesTextToFingerprint(t *testing.T) {
	fp := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if !Check(fp, []byte("hello")) || Check(fp, []byte("hellO")) {
		t.Fatal("the text must hash to its fingerprint")
	}
}
