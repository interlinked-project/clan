package submit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/stellar/go/keypair"
	"github.com/stellar/go/xdr"
)

// Signer approves one account's part of a call. A key held here is one;
// a passkey on another device is another, and does not come through here:
// its signature is given to Attach.
type Signer interface {
	Address() string
	// Sign signs the 32 bytes that name what is being approved.
	Sign(hash [32]byte) (xdr.ScVal, error)
}

// KeySigner approves with a secret key. It is for test accounts that hold
// no value, such as the sessions' accounts on the test network.
type KeySigner struct{ kp *keypair.Full }

// NewKeySigner reads a secret key (S…).
func NewKeySigner(secret string) (*KeySigner, error) {
	kp, err := keypair.ParseFull(secret)
	if err != nil {
		return nil, errors.New("not a secret key")
	}
	return &KeySigner{kp}, nil
}

// Address is the account's public address.
func (k *KeySigner) Address() string { return k.kp.Address() }

// Sign makes the signature an account of this kind is checked against: a
// list of one entry holding the public key and the signature.
func (k *KeySigner) Sign(hash [32]byte) (xdr.ScVal, error) {
	sig, err := k.kp.Sign(hash[:])
	if err != nil {
		return xdr.ScVal{}, err
	}
	raw := k.kp.Address()
	pub, err := xdr.AddressToAccountId(raw)
	if err != nil || pub.Ed25519 == nil {
		return xdr.ScVal{}, errors.New("not an account key")
	}
	return scv.Vec(scv.Map(map[string]xdr.ScVal{
		"public_key": scv.RawBytes(pub.Ed25519[:]),
		"signature":  scv.RawBytes(sig)})), nil
}

// Pending is a call that is built but not yet sent: what it does, who must
// approve it and what each has approved. It is plain text (JSON) so it can
// be saved, passed to the people who must approve and read back.
type Pending struct {
	Passphrase   string   `json:"passphrase"`
	Source       string   `json:"source"` // pays the fee, signs the transaction
	Sequence     int64    `json:"sequence"`
	HostFunction string   `json:"host_function"` // base64 XDR
	Auth         []string `json:"auth"`          // base64 XDR, one each
	Data         string   `json:"data"`          // resources, base64 XDR
	Fee          int64    `json:"fee"`
}

// expiry is how many ledgers (about five seconds each) an approval lasts:
// a little over an hour, long enough for people on other devices.
const expiry = 720

// Prepare builds a call, asks the RPC what it needs and who must approve
// it, and sets how long those approvals last.
func Prepare(
	ctx context.Context, c *rpc.Client, passphrase, source string,
	hf xdr.HostFunction,
) (*Pending, error) {
	seq, err := Sequence(ctx, c, source)
	if err != nil {
		return nil, err
	}
	b, err := Unsigned(source, seq, hf)
	if err != nil {
		return nil, err
	}
	sim, err := c.Simulate(ctx, b)
	if err != nil {
		return nil, err
	}
	if len(sim.Results) == 0 {
		return nil, errors.New("the simulation gave no result")
	}
	hfb, err := xdr.MarshalBase64(hf)
	if err != nil {
		return nil, err
	}
	p := &Pending{Passphrase: passphrase, Source: source, Sequence: seq,
		HostFunction: hfb, Data: sim.TransactionData}
	p.Fee, _ = strconv.ParseInt(sim.MinResourceFee, 10, 64)
	for _, a := range sim.Results[0].Auth {
		var e xdr.SorobanAuthorizationEntry
		if err := xdr.SafeUnmarshalBase64(a, &e); err != nil {
			return nil, err
		}
		if cr := e.Credentials; cr.Type ==
			xdr.SorobanCredentialsTypeSorobanCredentialsAddress {
			cr.Address.SignatureExpirationLedger =
				xdr.Uint32(sim.LatestLedger + expiry)
		}
		s, err := xdr.MarshalBase64(e)
		if err != nil {
			return nil, err
		}
		p.Auth = append(p.Auth, s)
	}
	return p, nil
}

func (p *Pending) entries() ([]xdr.SorobanAuthorizationEntry, error) {
	out := make([]xdr.SorobanAuthorizationEntry, len(p.Auth))
	for i, a := range p.Auth {
		if err := xdr.SafeUnmarshalBase64(a, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (p *Pending) put(es []xdr.SorobanAuthorizationEntry) error {
	for i, e := range es {
		s, err := xdr.MarshalBase64(e)
		if err != nil {
			return err
		}
		p.Auth[i] = s
	}
	return nil
}

// Need is one approval still missing.
type Need struct {
	Account string `json:"account"`
	// Hash is what the account approves, in hex: it covers the call, the
	// network, the account's own counter and the time it lasts.
	Hash string `json:"hash"`
	// Expires is the ledger after which the approval is no use.
	Expires uint32 `json:"expires"`
}

func hashOf(
	passphrase string, e xdr.SorobanAuthorizationEntry,
) ([32]byte, error) {
	a := e.Credentials.Address
	pre := xdr.HashIdPreimage{
		Type: xdr.EnvelopeTypeEnvelopeTypeSorobanAuthorization,
		SorobanAuthorization: &xdr.HashIdPreimageSorobanAuthorization{
			NetworkId:                 sha256.Sum256([]byte(passphrase)),
			Nonce:                     a.Nonce,
			SignatureExpirationLedger: a.SignatureExpirationLedger,
			Invocation:                e.RootInvocation}}
	raw, err := pre.MarshalBinary()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func isAddr(e xdr.SorobanAuthorizationEntry) bool {
	return e.Credentials.Type ==
		xdr.SorobanCredentialsTypeSorobanCredentialsAddress
}

func signed(e xdr.SorobanAuthorizationEntry) bool {
	return e.Credentials.Address.Signature.Type != xdr.ScValTypeScvVoid
}

func who(e xdr.SorobanAuthorizationEntry) string {
	s, _ := e.Credentials.Address.Address.String()
	return s
}

// AddressOnly refuses a call that carries an approval of the kind that the
// transaction's own signer gives: whoever pays would then be approving it
// without knowing. A relay that pays for others must check this.
func (p *Pending) AddressOnly() error {
	es, err := p.entries()
	if err != nil {
		return err
	}
	for _, e := range es {
		if !isAddr(e) {
			return errors.New("an approval is not tied to an account")
		}
	}
	return nil
}

// Needs lists the approvals still missing.
func (p *Pending) Needs() ([]Need, error) {
	es, err := p.entries()
	if err != nil {
		return nil, err
	}
	out := []Need{}
	for _, e := range es {
		if !isAddr(e) || signed(e) {
			continue
		}
		h, err := hashOf(p.Passphrase, e)
		if err != nil {
			return nil, err
		}
		out = append(out, Need{who(e), hex.EncodeToString(h[:]),
			uint32(e.Credentials.Address.SignatureExpirationLedger)})
	}
	return out, nil
}

// Sign gives the approvals the signer's account owes. It says how many.
func (p *Pending) Sign(s Signer) (int, error) {
	es, err := p.entries()
	if err != nil {
		return 0, err
	}
	n := 0
	for i, e := range es {
		if !isAddr(e) || signed(e) || who(e) != s.Address() {
			continue
		}
		h, err := hashOf(p.Passphrase, e)
		if err != nil {
			return n, err
		}
		sig, err := s.Sign(h)
		if err != nil {
			return n, err
		}
		es[i].Credentials.Address.Signature = sig
		n++
	}
	return n, p.put(es)
}

// Attach puts in an approval made elsewhere: the signature value, as base64
// XDR, for the account. It is checked when the call is sent.
func (p *Pending) Attach(account, signature string) (int, error) {
	var sig xdr.ScVal
	if err := xdr.SafeUnmarshalBase64(signature, &sig); err != nil {
		return 0, err
	}
	es, err := p.entries()
	if err != nil {
		return 0, err
	}
	n := 0
	for i, e := range es {
		if isAddr(e) && !signed(e) && who(e) == account {
			es[i].Credentials.Address.Signature = sig
			n++
		}
	}
	return n, p.put(es)
}

// Send checks that every approval is there, asks the RPC once more with
// them in (so the resources and the fee are exact), signs the transaction
// with the fee payer and sends it. It waits for the result.
func (p *Pending) Send(
	ctx context.Context, c *rpc.Client, payer Signer,
) (rpc.Outcome, error) {
	if payer.Address() != p.Source {
		return rpc.Outcome{}, errors.New("not the account that pays")
	}
	left, err := p.Needs()
	if err != nil {
		return rpc.Outcome{}, err
	}
	if len(left) > 0 {
		return rpc.Outcome{}, fmt.Errorf("%d approvals are missing, "+
			"first from %s", len(left), left[0].Account)
	}
	es, err := p.entries()
	if err != nil {
		return rpc.Outcome{}, err
	}
	var hf xdr.HostFunction
	if err := xdr.SafeUnmarshalBase64(p.HostFunction, &hf); err != nil {
		return rpc.Outcome{}, err
	}
	var data xdr.SorobanTransactionData
	if err := xdr.SafeUnmarshalBase64(p.Data, &data); err != nil {
		return rpc.Outcome{}, err
	}
	draft, err := tx(p.Source, p.Sequence, hf, es, &data, p.Fee)
	if err != nil {
		return rpc.Outcome{}, err
	}
	b, err := draft.Base64()
	if err != nil {
		return rpc.Outcome{}, err
	}
	sim, err := c.Simulate(ctx, b)
	if err != nil {
		return rpc.Outcome{}, fmt.Errorf("with the approvals in: %w", err)
	}
	if err := xdr.SafeUnmarshalBase64(sim.TransactionData, &data); err != nil {
		return rpc.Outcome{}, err
	}
	fee, _ := strconv.ParseInt(sim.MinResourceFee, 10, 64)
	final, err := tx(p.Source, p.Sequence, hf, es, &data, fee+fee/5+10000)
	if err != nil {
		return rpc.Outcome{}, err
	}
	kp, ok := payer.(*KeySigner)
	if !ok {
		return rpc.Outcome{}, errors.New("the payer must hold a key here")
	}
	final, err = final.Sign(p.Passphrase, kp.kp)
	if err != nil {
		return rpc.Outcome{}, err
	}
	out, err := final.Base64()
	if err != nil {
		return rpc.Outcome{}, err
	}
	hash, err := c.Send(ctx, out)
	if err != nil {
		return rpc.Outcome{}, err
	}
	wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	o, err := c.Wait(wait, hash, 2*time.Second)
	if err == nil && o.Status != "SUCCESS" {
		err = fmt.Errorf("the network says %s (transaction %s)", o.Status,
			hash)
	}
	return o, err
}

// Save writes the pending call to a file only its owner may read.
func (p *Pending) Save(path string) error {
	raw, err := json.MarshalIndent(p, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// Load reads a pending call back.
func Load(path string) (*Pending, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p Pending
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Check asks the network whether the call, with the approvals that are in,
// would be accepted, and sends nothing. It is how the operator sees that a
// member holds their account: the network itself runs the account's check.
func (p *Pending) Check(ctx context.Context, c *rpc.Client) error {
	left, err := p.Needs()
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return fmt.Errorf("%d approvals are missing", len(left))
	}
	es, err := p.entries()
	if err != nil {
		return err
	}
	var hf xdr.HostFunction
	if err := xdr.SafeUnmarshalBase64(p.HostFunction, &hf); err != nil {
		return err
	}
	var data xdr.SorobanTransactionData
	if err := xdr.SafeUnmarshalBase64(p.Data, &data); err != nil {
		return err
	}
	draft, err := tx(p.Source, p.Sequence, hf, es, &data, p.Fee)
	if err != nil {
		return err
	}
	b, err := draft.Base64()
	if err != nil {
		return err
	}
	_, err = c.Simulate(ctx, b)
	return err
}
