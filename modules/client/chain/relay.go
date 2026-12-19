package chain

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/submit"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/stellar/go/xdr"
)

// Relay prepares and sends members' calls. It holds one key, the operator's
// fee payer: it pays the fee and signs the transaction, nothing else. What
// a member approves, the member signs; the operator cannot change it.
type Relay struct {
	RPC        *rpc.Client
	Passphrase string
	Clan       string // the contracts a call may name
	Votes      string
	Payer      *submit.KeySigner
}

var (
	_ api.Builder = (*Relay)(nil)
	_ api.Relayer = (*Relay)(nil)
	_ api.Prover  = (*Relay)(nil)
)

func (r *Relay) host(c api.Call) (xdr.HostFunction, error) {
	if c.Contract == "" || (c.Contract != r.Clan && c.Contract != r.Votes) {
		return xdr.HostFunction{}, errors.New("not a contract of this clan")
	}
	args, err := Args(c.Function, c.Args)
	if err != nil {
		return xdr.HostFunction{}, err
	}
	return submit.Invoke(c.Contract, c.Function, args)
}

// Build asks the network what the member has to approve. It refuses a call
// that asks for anyone's approval but the member's alone.
func (r *Relay) Build(
	ctx context.Context, account string, c api.Call,
) (api.Built, error) {
	hf, err := r.host(c)
	if err != nil {
		return api.Built{}, err
	}
	p, err := submit.Prepare(ctx, r.RPC, r.Passphrase, r.Payer.Address(), hf)
	if err != nil {
		return api.Built{}, err
	}
	if err := p.AddressOnly(); err != nil {
		return api.Built{}, err
	}
	need, err := p.Needs()
	if err != nil {
		return api.Built{}, err
	}
	if len(need) != 1 || need[0].Account != account {
		return api.Built{}, errors.New(
			"this call needs the approval of someone other than you alone")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return api.Built{}, err
	}
	return api.Built{XDR: base64.StdEncoding.EncodeToString(raw),
		Challenge: need[0].Hash}, nil
}

// attach opens what came back, checks that it is the call that was asked
// for, and puts in the member's approval. The signature is the passkey's
// answer as JSON, or the signature value as base64 XDR for an account with
// a key.
func (r *Relay) attach(s api.Signed) (*submit.Pending, error) {
	raw, err := base64.StdEncoding.DecodeString(s.XDR)
	if err != nil {
		return nil, errors.New("unreadable xdr")
	}
	var p submit.Pending
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, errors.New("unreadable xdr")
	}
	hf, err := r.host(s.Call)
	if err != nil {
		return nil, err
	}
	want, err := xdr.MarshalBase64(hf)
	if err != nil {
		return nil, err
	}
	if p.HostFunction != want {
		return nil, errors.New("this is not the call you signed for")
	}
	if p.Source != r.Payer.Address() || p.Passphrase != r.Passphrase {
		return nil, errors.New("not prepared by this operator")
	}
	if err := p.AddressOnly(); err != nil {
		return nil, err
	}
	var n int
	if strings.HasPrefix(strings.TrimSpace(s.Signature), "{") {
		a, err := submit.ParsePasskey(s.Signature)
		if err != nil {
			return nil, err
		}
		n, err = p.AttachPasskey(s.Account, a)
		if err != nil {
			return nil, err
		}
	} else if n, err = p.Attach(s.Account, s.Signature); err != nil {
		return nil, fmt.Errorf("unreadable signature: %w", err)
	}
	if n != 1 {
		return nil, errors.New("you were not asked to approve this call")
	}
	return &p, nil
}

// Relay sends the call the member approved and pays for it.
func (r *Relay) Relay(ctx context.Context, s api.Signed) (string, error) {
	p, err := r.attach(s)
	if err != nil {
		return "", err
	}
	o, err := p.Send(ctx, r.RPC, r.Payer)
	if err != nil {
		return "", err
	}
	return o.Hash, nil
}

// Allow says whether the member who approved the clan's `prove` call holds
// their account and is a member: it asks the network to run the call with
// the approval, and sends nothing. It is how an operator checks a caller
// before showing what only members may read (api.Access).
func (r *Relay) Allow(ctx context.Context, s api.Signed) error {
	if s.Call.Function != "prove" || s.Call.Contract != r.Clan {
		return errors.New("not a proof of membership")
	}
	p, err := r.attach(s)
	if err != nil {
		return err
	}
	if err := p.Check(ctx, r.RPC); err != nil {
		return fmt.Errorf("the network does not accept it: %w", err)
	}
	return nil
}
