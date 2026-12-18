package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/interlinked-project/clan/modules/fake"
	"github.com/interlinked-project/clan/modules/handler/api"
)

// gate lets in the account it was told about, for the file it was told of.
type gate struct {
	member string
	seen   []api.Signed
}

func (g *gate) Allow(_ context.Context, s api.Signed) error {
	g.seen = append(g.seen, s)
	if s.Account != g.member || s.Signature != "good" {
		return errors.New("not a member who signed")
	}
	return nil
}

func gated(t *testing.T) (*httptest.Server, *gate, *fake.Chain) {
	t.Helper()
	who := []string{fake.Address(1), fake.Address(2), fake.Address(3)}
	chain, err := fake.New(clanID, votesID, who)
	if err != nil {
		t.Fatal(err)
	}
	g := &gate{member: who[0]}
	srv := httptest.NewServer(api.New(api.Services{
		ClanID: clanID, VotesID: votesID, Clan: chain, Votes: chain,
		Texts: chain, Notices: chain, Relay: chain, Gate: g,
	}))
	t.Cleanup(srv.Close)
	return srv, g, chain
}

func upload(t *testing.T, url string, u api.Upload) *http.Response {
	t.Helper()
	b, _ := json.Marshal(u)
	resp, err := http.Post(url+base+"texts", "application/json",
		bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestOnlyAMemberWhoSignedMayPublish(t *testing.T) {
	srv, g, chain := gated(t)
	data := []byte("a picture, or a proposal, or anything")
	sum := sha256.Sum256(data)
	fp := hex.EncodeToString(sum[:])
	enc := base64.StdEncoding.EncodeToString(data)

	// bytes alone, as before, are not enough
	resp, _ := http.Post(srv.URL+base+"texts", "text/plain",
		bytes.NewReader(data))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("raw bytes: %d", resp.StatusCode)
	}
	// a stranger, and a member who did not sign
	bad := []api.Upload{
		{Account: fake.Address(9), Data: enc, Signature: "good"},
		{Account: g.member, Data: enc, Signature: "bad"},
	}
	for _, u := range bad {
		if r := upload(t, srv.URL, u); r.StatusCode != http.StatusForbidden {
			t.Errorf("%+v: %d", u, r.StatusCode)
		}
	}
	if _, ok, _ := chain.Get(context.Background(), fp); ok {
		t.Fatal("a file nobody vouched for was kept")
	}
	// the member who signed
	r := upload(t, srv.URL, api.Upload{Account: g.member, Data: enc,
		XDR: "x", Signature: "good"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("%d", r.StatusCode)
	}
	if _, ok, _ := chain.Get(context.Background(), fp); !ok {
		t.Error("the file was not kept")
	}
	// what the member signed is for exactly these bytes: the call is made
	// from the file, never taken from the sender
	last := g.seen[len(g.seen)-1]
	if last.Call.Function != "prove" || last.Call.Contract != clanID ||
		last.Call.Args[1] != fp || last.XDR != "x" {
		t.Errorf("%+v", last)
	}
	// nothing, or something that is not base64, is refused
	for _, u := range []api.Upload{
		{Account: g.member, Data: "", Signature: "good"},
		{Account: g.member, Data: "!!", Signature: "good"},
	} {
		if r := upload(t, srv.URL, u); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%+v: %d", u, r.StatusCode)
		}
	}
}

func TestPublishingIsPreparedLikeAnyOtherCall(t *testing.T) {
	r := newRig(t, 4)
	fp := fakeFP()
	var p api.Prepared
	if code := r.post("tx/prepare", api.Request{Account: r.who[0],
		Do: "publish", Fingerprint: fp}, &p); code != 200 {
		t.Fatalf("%d", code)
	}
	if p.Call.Function != "prove" || p.Call.Args[1] != fp ||
		p.Words == "" {
		t.Fatalf("%+v", p)
	}
	// a stranger is refused before anyone signs
	if code := r.post("tx/prepare", api.Request{Account: r.who[3],
		Do: "publish", Fingerprint: fp}, nil); code != 422 {
		t.Errorf("a stranger: %d", code)
	}
	if code := r.post("tx/prepare", api.Request{Account: r.who[0],
		Do: "publish", Fingerprint: "zz"}, nil); code != 422 {
		t.Errorf("no fingerprint: %d", code)
	}
}

func fakeFP() string { return hex.EncodeToString(bytes.Repeat([]byte{7}, 32)) }
