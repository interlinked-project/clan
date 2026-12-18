package chain

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/interlinked-project/clan/modules/client/submit"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/stellar/go/keypair"
	"github.com/stellar/go/xdr"
)

const contractFn = xdr.
	SorobanAuthorizedFunctionTypeSorobanAuthorizedFunctionTypeContractFn

// net is a stand-in network. It asks for the approval of the accounts in
// who, as credentials of the kind its test needs.
type net struct {
	t      *testing.T
	payer  xdr.AccountId
	who    []xdr.ScAddress
	source bool // ask for the kind of approval the payer would give
	reject bool // the network would refuse the call
	sent   string
}

func (n *net) entry(a xdr.ScAddress) xdr.SorobanAuthorizationEntry {
	e := xdr.SorobanAuthorizationEntry{
		Credentials: xdr.SorobanCredentials{
			Type: xdr.SorobanCredentialsTypeSorobanCredentialsAddress,
			Address: &xdr.SorobanAddressCredentials{
				Address: a, Nonce: 9,
				Signature: xdr.ScVal{Type: xdr.ScValTypeScvVoid}}},
		RootInvocation: xdr.SorobanAuthorizedInvocation{
			Function: xdr.SorobanAuthorizedFunction{
				Type: contractFn,
				ContractFn: &xdr.InvokeContractArgs{
					ContractAddress: xdr.ScAddress{
						Type:       xdr.ScAddressTypeScAddressTypeContract,
						ContractId: &xdr.ContractId{}},
					FunctionName: "leave"}}}}
	if n.source {
		e.Credentials = xdr.SorobanCredentials{
			Type: xdr.SorobanCredentialsTypeSorobanCredentialsSourceAccount}
	}
	return e
}

func (n *net) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string `json:"method"`
		Params struct {
			Transaction string `json:"transaction"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var res any
	switch req.Method {
	case "getLedgerEntries":
		res = map[string]any{"entries": []any{map[string]string{
			"xdr": mbs(n.t, xdr.LedgerEntryData{
				Type: xdr.LedgerEntryTypeAccount,
				Account: &xdr.AccountEntry{
					AccountId: n.payer, SeqNum: 5}})}}}
	case "simulateTransaction":
		if n.reject {
			res = map[string]any{"error": "HostError: Error(Contract, #1)"}
			break
		}
		auth := []string{}
		for _, a := range n.who {
			auth = append(auth, mbs(n.t, n.entry(a)))
		}
		res = map[string]any{
			"results": []any{map[string]any{"auth": auth,
				"xdr": mbs(n.t, scv.Void())}},
			"transactionData": mbs(n.t, xdr.SorobanTransactionData{}),
			"minResourceFee":  "1000", "latestLedger": 100}
	case "sendTransaction":
		n.sent = req.Params.Transaction
		res = map[string]string{"status": "PENDING", "hash": "ab12"}
	case "getTransaction":
		res = map[string]any{"status": "SUCCESS", "ledger": 101}
	}
	out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
		"result": res})
	_, _ = w.Write(out)
}

func mbs(t *testing.T, v any) string {
	t.Helper()
	s, err := xdr.MarshalBase64(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func scAddr(t *testing.T, s string) xdr.ScAddress {
	t.Helper()
	a, err := scv.Address(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func setup(t *testing.T, member string) (*Relay, *net, string) {
	t.Helper()
	kp, _ := keypair.Random()
	payer, err := submit.NewKeySigner(kp.Seed())
	if err != nil {
		t.Fatal(err)
	}
	n := &net{t: t}
	n.payer, _ = xdr.AddressToAccountId(payer.Address())
	n.who = []xdr.ScAddress{scAddr(t, member)}
	srv := httptest.NewServer(http.HandlerFunc(n.serve))
	t.Cleanup(srv.Close)
	return &Relay{RPC: rpc.New(srv.URL), Passphrase: submit.Testnet,
			Clan: contract(1), Votes: contract(2), Payer: payer}, n,
		payer.Address()
}

func leave(r *Relay, who string) api.Call {
	return api.Call{Contract: r.Clan, Function: "leave",
		Args: []any{who}}
}

func TestMemberSignsAndTheOperatorOnlyPays(t *testing.T) {
	kp, _ := keypair.Random()
	member, _ := submit.NewKeySigner(kp.Seed())
	r, n, _ := setup(t, member.Address())
	ctx := context.Background()
	call := leave(r, member.Address())
	b, err := r.Build(ctx, member.Address(), call)
	if err != nil || b.Challenge == "" || b.XDR == "" {
		t.Fatalf("%+v %v", b, err)
	}
	h, _ := hex.DecodeString(b.Challenge)
	var hash [32]byte
	copy(hash[:], h)
	sig, err := member.Sign(hash)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Relay(ctx, api.Signed{Account: member.Address(),
		Call: call, XDR: b.XDR, Signature: mbs(t, sig)})
	if err != nil || got != "ab12" {
		t.Fatalf("%q %v", got, err)
	}
	var env xdr.TransactionEnvelope
	if err := xdr.SafeUnmarshalBase64(n.sent, &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Operations()[0].Body.InvokeHostFunctionOp.Auth) != 1 {
		t.Error("the member's approval is not in what was sent")
	}
}

func TestRelayRefusesWhatWasNotAskedFor(t *testing.T) {
	kp, _ := keypair.Random()
	member, _ := submit.NewKeySigner(kp.Seed())
	r, n, _ := setup(t, member.Address())
	ctx := context.Background()
	call := leave(r, member.Address())
	b, err := r.Build(ctx, member.Address(), call)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := hex.DecodeString(b.Challenge)
	var hash [32]byte
	copy(hash[:], h)
	sig, _ := member.Sign(hash)
	good := api.Signed{Account: member.Address(), Call: call, XDR: b.XDR,
		Signature: mbs(t, sig)}
	other := good
	other.Call = api.Call{Contract: r.Clan, Function: "accept",
		Args: []any{member.Address(), 1}}
	elsewhere := good
	elsewhere.Call.Contract = contract(9)
	stranger := good
	stranger.Account = account(t)
	nosig := good
	nosig.Signature = ""
	for name, s := range map[string]api.Signed{
		"another call than the one prepared": other,
		"a contract that is not the clan's":  elsewhere,
		"a signature from someone not asked": stranger,
		"no signature":                       nosig,
	} {
		n.sent = ""
		if _, err := r.Relay(ctx, s); err == nil || n.sent != "" {
			t.Errorf("%s: sent=%v err=%v", name, n.sent != "", err)
		}
	}
	// an approval of the kind the payer gives, put in by the sender
	raw, _ := base64.StdEncoding.DecodeString(b.XDR)
	var p submit.Pending
	_ = json.Unmarshal(raw, &p)
	p.Auth = append(p.Auth, mbs(t, xdr.SorobanAuthorizationEntry{
		Credentials: xdr.SorobanCredentials{Type: xdr.
			SorobanCredentialsTypeSorobanCredentialsSourceAccount},
		RootInvocation: xdr.SorobanAuthorizedInvocation{
			Function: xdr.SorobanAuthorizedFunction{Type: contractFn,
				ContractFn: &xdr.InvokeContractArgs{
					ContractAddress: xdr.ScAddress{
						Type:       xdr.ScAddressTypeScAddressTypeContract,
						ContractId: &xdr.ContractId{}},
					FunctionName: "leave"}}}}))
	raw, _ = json.Marshal(p)
	smuggled := good
	smuggled.XDR = base64.StdEncoding.EncodeToString(raw)
	n.sent = ""
	if _, err := r.Relay(ctx, smuggled); err == nil || n.sent != "" {
		t.Errorf("sent=%v err=%v", n.sent != "", err)
	}
	// a call that needs someone else's approval is not built
	if _, err := r.Build(ctx, account(t), call); err == nil {
		t.Error("built a call for an account that is not asked")
	}
	// the payer's own approval, which the signed transaction would give
	// by itself, is never accepted
	n.source = true
	if _, err := r.Build(ctx, member.Address(), call); err == nil {
		t.Error("built a call that the payer would approve unknowingly")
	}
}

func TestPasskeyAnswerIsRelayed(t *testing.T) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	acct := contract(7) // an account of the passkey kind is a contract
	r, n, _ := setup(t, acct)
	ctx := context.Background()
	call := leave(r, acct)
	b, err := r.Build(ctx, acct, call)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := hex.DecodeString(b.Challenge)
	cd, _ := json.Marshal(map[string]string{"type": "webauthn.get",
		"challenge": base64.RawURLEncoding.EncodeToString(h)})
	auth := append(make([]byte, 32), 0x05, 0, 0, 0, 1)
	ch := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, auth...), ch[:]...))
	rr, ss, _ := ecdsa.Sign(rand.Reader, k, digest[:])
	der, _ := asn1.Marshal(struct{ R, S *big.Int }{rr, ss})
	text, _ := json.Marshal(submit.Passkey{AuthenticatorData: auth,
		ClientDataJSON: cd, Signature: der,
		PublicKey: elliptic.Marshal(elliptic.P256(), k.X, k.Y)})
	hash, err := r.Relay(ctx, api.Signed{Account: acct, Call: call,
		XDR: b.XDR, Signature: string(text)})
	if err != nil || hash != "ab12" || n.sent == "" {
		t.Fatalf("%q %v", hash, err)
	}
	// an answer made for another request is not sent
	n.sent = ""
	bad := strings.Replace(string(text), "client_data_json\":\"",
		"client_data_json\":\"AA", 1)
	if _, err := r.Relay(ctx, api.Signed{Account: acct, Call: call,
		XDR: b.XDR, Signature: bad}); err == nil || n.sent != "" {
		t.Errorf("sent=%v err=%v", n.sent != "", err)
	}
}

func TestAMemberProvesAFileWithoutAnythingBeingSent(t *testing.T) {
	kp, _ := keypair.Random()
	member, _ := submit.NewKeySigner(kp.Seed())
	r, n, _ := setup(t, member.Address())
	ctx := context.Background()
	fp := hex.EncodeToString(make([]byte, 32))
	call := api.Call{Contract: r.Clan, Function: "prove",
		Args: []any{member.Address(), fp}}
	b, err := r.Build(ctx, member.Address(), call)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := hex.DecodeString(b.Challenge)
	var hash [32]byte
	copy(hash[:], h)
	sig, _ := member.Sign(hash)
	good := api.Signed{Account: member.Address(), Call: call, XDR: b.XDR,
		Signature: mbs(t, sig)}
	if err := r.Allow(ctx, good); err != nil || n.sent != "" {
		t.Fatalf("%v sent=%v", err, n.sent != "")
	}
	// the same approval for another file is not an approval of this one
	other := good
	other.Call.Args = []any{member.Address(), strings.Repeat("11", 32)}
	nosig := good
	nosig.Signature = ""
	notProve := good
	notProve.Call = leave(r, member.Address())
	for name, s := range map[string]api.Signed{
		"another file": other, "no signature": nosig,
		"not a proof": notProve,
	} {
		if err := r.Allow(ctx, s); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
	// the network says no (not a member): not allowed
	n.reject = true
	if err := r.Allow(ctx, good); err == nil {
		t.Error("allowed although the network refused")
	}
}
