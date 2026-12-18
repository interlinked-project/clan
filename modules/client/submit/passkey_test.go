package submit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

// answer is what a browser does: it signs authenticator data followed by
// the hash of the client data, which holds the challenge.
func answer(t *testing.T, k *ecdsa.PrivateKey, challenge []byte,
	typ string, flip bool) Passkey {
	t.Helper()
	cd, _ := json.Marshal(map[string]string{
		"type": typ, "origin": "https://inl.one",
		"challenge": base64.RawURLEncoding.EncodeToString(challenge)})
	auth := append(make([]byte, 32), 0x05, 0, 0, 0, 1)
	ch := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, auth...), ch[:]...))
	r, s, err := ecdsa.Sign(rand.Reader, k, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	order := elliptic.P256().Params().N
	if flip { // the other valid form, with the larger S
		if s.Cmp(new(big.Int).Rsh(order, 1)) <= 0 {
			s = new(big.Int).Sub(order, s)
		}
	}
	der, err := asn1.Marshal(ecdsaSig{r, s})
	if err != nil {
		t.Fatal(err)
	}
	return Passkey{AuthenticatorData: auth, ClientDataJSON: cd,
		PublicKey: elliptic.Marshal(elliptic.P256(), k.X, k.Y),
		Signature: der}
}

func field(v xdr.ScVal, name string) []byte {
	for _, f := range **v.Map {
		if string(*f.Key.Sym) == name {
			return *f.Val.Bytes
		}
	}
	return nil
}

func TestPasskeyAnswerBecomesWhatTheLedgerReads(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var h [32]byte
	rand.Read(h[:])
	for _, flip := range []bool{false, true} {
		a := answer(t, k, h[:], "webauthn.get", flip)
		v, err := a.Value(h)
		if err != nil {
			t.Fatal(err)
		}
		sig := field(v, "signature")
		if len(sig) != 64 {
			t.Fatalf("signature is %d bytes", len(sig))
		}
		s := new(big.Int).SetBytes(sig[32:])
		if s.Cmp(new(big.Int).Rsh(elliptic.P256().Params().N, 1)) > 0 {
			t.Error("S is the larger form; the ledger refuses it")
		}
		// the compact signature must verify over what the browser signed
		cd := field(v, "client_data_json")
		ch := sha256.Sum256(cd)
		digest := sha256.Sum256(append(
			append([]byte{}, field(v, "authenticator_data")...), ch[:]...))
		if !ecdsa.Verify(&k.PublicKey, digest[:],
			new(big.Int).SetBytes(sig[:32]), s) {
			t.Error("the signature does not verify")
		}
	}
}

func TestPasskeyAnswerForAnotherRequestIsRefused(t *testing.T) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	var h, other [32]byte
	rand.Read(h[:])
	rand.Read(other[:])
	if _, err := answer(t, k, other[:], "webauthn.get", false).
		Value(h); err == nil {
		t.Error("an answer to another challenge was taken")
	}
	if _, err := answer(t, k, h[:], "webauthn.create", false).
		Value(h); err == nil {
		t.Error("a key creation was taken as a sign-in")
	}
	a := answer(t, k, h[:], "webauthn.get", false)
	a.PublicKey = a.PublicKey[:10]
	if _, err := a.Value(h); err == nil {
		t.Error("an answer with no passkey was taken")
	}
	a = answer(t, k, h[:], "webauthn.get", false)
	a.Signature = []byte{1, 2, 3}
	if _, err := a.Value(h); err == nil {
		t.Error("a broken signature was taken")
	}
}

func TestAttachPasskeyFillsOnlyThatAccount(t *testing.T) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	var id [32]byte
	rand.Read(id[:])
	c1, _ := strkey.Encode(strkey.VersionByteContract, id[:])
	id[0] ^= 1
	c2, _ := strkey.Encode(strkey.VersionByteContract, id[:])
	p := &Pending{Passphrase: Testnet}
	for _, c := range []string{c1, c2} {
		raw, _ := strkey.Decode(strkey.VersionByteContract, c)
		var cid xdr.ContractId
		copy(cid[:], raw)
		e := xdr.SorobanAuthorizationEntry{
			Credentials: xdr.SorobanCredentials{
				Type: xdr.SorobanCredentialsTypeSorobanCredentialsAddress,
				Address: &xdr.SorobanAddressCredentials{
					Address: xdr.ScAddress{
						Type:       xdr.ScAddressTypeScAddressTypeContract,
						ContractId: &cid},
					Nonce: 7, SignatureExpirationLedger: 100,
					Signature: xdr.ScVal{Type: xdr.ScValTypeScvVoid}}},
			RootInvocation: xdr.SorobanAuthorizedInvocation{
				Function: xdr.SorobanAuthorizedFunction{
					Type: contractFn, ContractFn: &xdr.InvokeContractArgs{
						ContractAddress: xdr.ScAddress{
							Type:       xdr.ScAddressTypeScAddressTypeContract,
							ContractId: &cid},
						FunctionName: "leave"}}}}
		p.Auth = append(p.Auth, mb(t, e))
	}
	need, err := p.Needs()
	if err != nil || len(need) != 2 {
		t.Fatal(need, err)
	}
	var h [32]byte
	hb := mustHex(t, need[0].Hash)
	copy(h[:], hb)
	n, err := p.AttachPasskey(c1, answer(t, k, h[:], "webauthn.get", false))
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	left, _ := p.Needs()
	if len(left) != 1 || left[0].Account != c2 {
		t.Errorf("left: %v", left)
	}
	// an answer made for the other account's request does not fit this one
	if _, err := p.AttachPasskey(c2,
		answer(t, k, h[:], "webauthn.get", false)); err == nil {
		t.Error("an answer made for another account was taken")
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
