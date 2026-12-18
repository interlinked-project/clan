package submit

import (
	"bytes"
	"crypto/elliptic"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"

	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/stellar/go/xdr"
)

// Passkey is what a browser gives back when a passkey signs: the same four
// fields the page already sends to the app (bytes travel as base64 in JSON).
type Passkey struct {
	AuthenticatorData []byte `json:"authenticator_data"`
	ClientDataJSON    []byte `json:"client_data_json"`
	// PublicKey names which of the account's passkeys signed, SEC-1 (65
	// bytes).
	PublicKey []byte `json:"public_key"`
	// Signature is as the browser gives it: ASN.1 DER.
	Signature []byte `json:"signature"`
}

const keyLength = 65

type ecdsaSig struct{ R, S *big.Int }

// compact turns the DER signature into the 64 bytes the ledger reads (R,
// then S). A signature has two valid forms, S and the curve order less S;
// the ledger accepts only the one with the smaller S.
func compact(der []byte) ([]byte, error) {
	var sig ecdsaSig
	rest, err := asn1.Unmarshal(der, &sig)
	if err != nil || len(rest) != 0 {
		return nil, errors.New("not a signature")
	}
	order := elliptic.P256().Params().N
	for _, v := range []*big.Int{sig.R, sig.S} {
		if v == nil || v.Sign() <= 0 || v.Cmp(order) >= 0 {
			return nil, errors.New("not a P-256 signature")
		}
	}
	s := sig.S
	if s.Cmp(new(big.Int).Rsh(order, 1)) > 0 {
		s = new(big.Int).Sub(order, s)
	}
	out := make([]byte, 64)
	sig.R.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return out, nil
}

// ParsePasskey reads the JSON a page sends.
func ParsePasskey(text string) (Passkey, error) {
	var a Passkey
	d := json.NewDecoder(bytes.NewReader([]byte(text)))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		return a, fmt.Errorf("unreadable passkey answer: %w", err)
	}
	return a, nil
}

// Value is the signature value the account contract reads. It refuses an
// answer that was not made for this challenge: the browser puts the
// challenge it was given into the signed client data.
func (a Passkey) Value(challenge [32]byte) (xdr.ScVal, error) {
	if len(a.PublicKey) != keyLength {
		return xdr.ScVal{}, errors.New("the answer does not name a passkey")
	}
	var data struct {
		Challenge string `json:"challenge"`
		Type      string `json:"type"`
	}
	if err := json.Unmarshal(a.ClientDataJSON, &data); err != nil {
		return xdr.ScVal{}, errors.New("unreadable client data")
	}
	if data.Type != "webauthn.get" {
		return xdr.ScVal{}, errors.New("the answer is not a sign-in")
	}
	got, err := base64.RawURLEncoding.DecodeString(data.Challenge)
	if err != nil || !bytes.Equal(got, challenge[:]) {
		return xdr.ScVal{}, errors.New(
			"the answer was made for another request")
	}
	sig, err := compact(a.Signature)
	if err != nil {
		return xdr.ScVal{}, err
	}
	// the contract expects the keys in alphabetical order; scv.Map sorts
	return scv.Map(map[string]xdr.ScVal{
		"authenticator_data": scv.RawBytes(a.AuthenticatorData),
		"client_data_json":   scv.RawBytes(a.ClientDataJSON),
		"public_key":         scv.RawBytes(a.PublicKey),
		"signature":          scv.RawBytes(sig),
	}), nil
}

// AttachPasskey puts a passkey's answer in for the account. The answer is
// checked against what the account has to approve (see Value). It says how
// many approvals it filled.
func (p *Pending) AttachPasskey(account string, a Passkey) (int, error) {
	es, err := p.entries()
	if err != nil {
		return 0, err
	}
	n := 0
	for i, e := range es {
		if !isAddr(e) || signed(e) || who(e) != account {
			continue
		}
		h, err := hashOf(p.Passphrase, e)
		if err != nil {
			return n, err
		}
		v, err := a.Value(h)
		if err != nil {
			return n, err
		}
		es[i].Credentials.Address.Signature = v
		n++
	}
	if n == 0 {
		return 0, nil
	}
	return n, p.put(es)
}
