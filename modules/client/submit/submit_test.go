package submit

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/stellar/go/keypair"
	"github.com/stellar/go/xdr"
)

const contractFn = xdr.
	SorobanAuthorizedFunctionTypeSorobanAuthorizedFunctionTypeContractFn

func key(t *testing.T) *KeySigner {
	t.Helper()
	kp, err := keypair.Random()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewKeySigner(kp.Seed())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mb(t *testing.T, v any) string {
	t.Helper()
	s, err := xdr.MarshalBase64(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// network is a stand-in for the RPC that asks three founders to approve the
// making of a contract and records what it is sent.
type network struct {
	t        *testing.T
	founders []string
	id       xdr.AccountId
	sent     string
	calls    []string
}

func (n *network) auth(a string) xdr.SorobanAuthorizationEntry {
	id, _ := xdr.AddressToAccountId(a)
	return xdr.SorobanAuthorizationEntry{
		Credentials: xdr.SorobanCredentials{
			Type: xdr.SorobanCredentialsTypeSorobanCredentialsAddress,
			Address: &xdr.SorobanAddressCredentials{
				Address: xdr.ScAddress{
					Type:      xdr.ScAddressTypeScAddressTypeAccount,
					AccountId: &id},
				Nonce:     xdr.Int64(len(a)),
				Signature: xdr.ScVal{Type: xdr.ScValTypeScvVoid}}},
		RootInvocation: xdr.SorobanAuthorizedInvocation{
			Function: xdr.SorobanAuthorizedFunction{
				Type: contractFn,
				ContractFn: &xdr.InvokeContractArgs{
					ContractAddress: xdr.ScAddress{
						Type:       xdr.ScAddressTypeScAddressTypeContract,
						ContractId: &xdr.ContractId{}},
					FunctionName: "__constructor"}}}}
}

func (n *network) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string `json:"method"`
		Params struct {
			Transaction string `json:"transaction"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	n.calls = append(n.calls, req.Method)
	var res any
	switch req.Method {
	case "getLedgerEntries":
		res = map[string]any{"entries": []any{map[string]string{
			"xdr": mb(n.t, xdr.LedgerEntryData{
				Type: xdr.LedgerEntryTypeAccount,
				Account: &xdr.AccountEntry{
					AccountId: n.id, SeqNum: 41}})}}}
	case "simulateTransaction":
		auth := []string{}
		for _, f := range n.founders {
			auth = append(auth, mb(n.t, n.auth(f)))
		}
		res = map[string]any{
			"results": []any{map[string]any{"auth": auth, "xdr": mb(n.t,
				scv.Void())}},
			"transactionData": mb(n.t, xdr.SorobanTransactionData{
				Ext: xdr.SorobanTransactionDataExt{V: 0}}),
			"minResourceFee": "1000", "latestLedger": 1000}
	case "sendTransaction":
		n.sent = req.Params.Transaction
		res = map[string]string{"status": "PENDING", "hash": "ab"}
	case "getTransaction":
		res = map[string]any{"status": "SUCCESS", "ledger": 1001}
	}
	out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
		"result": res})
	_, _ = w.Write(out)
}

func TestThreeFoundersApproveOneCall(t *testing.T) {
	a, b, c, payer := key(t), key(t), key(t), key(t)
	n := &network{t: t, founders: []string{a.Address(), b.Address(),
		c.Address()}}
	n.id, _ = xdr.AddressToAccountId(payer.Address())
	srv := httptest.NewServer(http.HandlerFunc(n.serve))
	defer srv.Close()
	rc := rpc.New(srv.URL)
	ctx := context.Background()
	hf, err := Create(payer.Address(), [32]byte{1}, [32]byte{2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Prepare(ctx, rc, Testnet, payer.Address(), hf)
	if err != nil {
		t.Fatal(err)
	}
	if p.Sequence != 41 || p.Fee != 1000 {
		t.Fatalf("%+v", p)
	}
	need, err := p.Needs()
	if err != nil || len(need) != 3 || need[0].Expires != 1000+expiry {
		t.Fatalf("%+v %v", need, err)
	}
	if _, err := p.Send(ctx, rc, payer); err == nil {
		t.Fatal("sending without the approvals must fail")
	}
	// the file carries the call between the people who approve it
	path := filepath.Join(t.TempDir(), "create.json")
	if err := p.Save(path); err != nil {
		t.Fatal(err)
	}
	p, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []Signer{a, b} {
		if k, err := p.Sign(s); err != nil || k != 1 {
			t.Fatalf("%d %v", k, err)
		}
	}
	if k, _ := p.Sign(a); k != 0 {
		t.Fatal("a signed part is not signed twice")
	}
	if left, _ := p.Needs(); len(left) != 1 ||
		left[0].Account != c.Address() {
		t.Fatalf("%+v", left)
	}
	if _, err := p.Send(ctx, rc, payer); err == nil {
		t.Fatal("one approval is still missing")
	}
	// the third founder approves on another device and hands the value back
	h := need[2].Hash
	raw := [32]byte{}
	for i := range raw {
		v, _ := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
		raw[i] = byte(v)
	}
	sig, err := c.Sign(raw)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := p.Attach(c.Address(), mb(t, sig)); err != nil || k != 1 {
		t.Fatalf("%d %v", k, err)
	}
	if o, err := p.Send(ctx, rc, payer); err != nil || o.Status != "SUCCESS" {
		t.Fatalf("%+v %v", o, err)
	}
	// what was sent carries every approval, each valid for its account
	var env xdr.TransactionEnvelope
	if err := xdr.SafeUnmarshalBase64(n.sent, &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Signatures()) != 1 {
		t.Fatal("the payer signs the transaction")
	}
	es := env.Operations()[0].Body.InvokeHostFunctionOp.Auth
	if len(es) != 3 {
		t.Fatalf("%d", len(es))
	}
	for _, e := range es {
		h, _ := hashOf(Testnet, e)
		list := **e.Credentials.Address.Signature.Vec
		m := **list[0].Map
		pub := []byte(*m[0].Val.Bytes)
		sig := []byte(*m[1].Val.Bytes)
		var u xdr.Uint256
		copy(u[:], pub)
		id := xdr.AccountId{Type: xdr.PublicKeyTypePublicKeyTypeEd25519,
			Ed25519: &u}
		kp, err := keypair.ParseAddress(id.Address())
		if err != nil {
			t.Fatal(err)
		}
		if err := kp.Verify(h[:], sig); err != nil {
			t.Fatalf("an approval does not verify: %v", err)
		}
	}
}

func TestTheAddressOfAContractIsKnownBeforeItIsMade(t *testing.T) {
	d := key(t).Address()
	one, err := ContractID(Testnet, d, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	two, _ := ContractID(Testnet, d, [32]byte{2})
	again, _ := ContractID(Testnet, d, [32]byte{1})
	other, _ := ContractID("another network", d, [32]byte{1})
	if one != again || one == two || one == other || one[0] != 'C' {
		t.Fatal(one, two, other)
	}
	if WasmHash([]byte("a")) != sha256.Sum256([]byte("a")) {
		t.Fatal("the name of code is its SHA-256")
	}
}
