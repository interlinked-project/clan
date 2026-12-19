// Command session sends calls to the contracts on the test network for a
// session's own test account, and takes part in calls that several accounts
// must approve, such as making a clan with three founders. The keys are
// read from .env.testnet (git ignores it) and are never printed. They are
// TEST keys with no value; an account that holds anything real, such as a
// passkey account, never comes here: it approves on its own device and its
// signature is handed to "attach".
package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/interlinked-project/clan/modules/client/chain"
	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/interlinked-project/clan/modules/client/submit"
	"github.com/stellar/go/xdr"
)

const envFile = ".env.testnet"

const help = `usage: session [-rpc URL] COMMAND ...

  addresses                         the public addresses of the test keys
  call NAME CONTRACT FUNCTION ARGS  one call, ARGS as the API gives them
                                    (a JSON list); NAME pays and approves
  upload NAME WASMFILE              store a contract's code; prints its hash
  create-clan NAME WASMHASH SALT CHARTER FOUNDER FOUNDER FOUNDER...
                                    prepare the clan; writes create.json
  create-votes NAME WASMHASH SALT CLAN WINDOW REVEAL SMALL
                                    prepare Votes, counted for that clan
  prepare NAME CONTRACT FUNCTION ARGS
                                    a call that several accounts approve,
                                    such as bind_votes; writes create.json
  needs FILE                        the approvals still missing
  sign FILE NAME                    give the approvals NAME owes
  attach FILE ACCOUNT SIGNATURE     put in an approval made elsewhere
  attach-passkey FILE ACCOUNT ANSWER
                                    put in a passkey's answer; ANSWER is
                                    the JSON file the page gave (it must
                                    be an answer to the challenge that
                                    "needs" shows for ACCOUNT)
  send FILE NAME                    NAME pays and sends it, once complete

NAME is business, applications or infrastructure. SALT is 64 hex digits.`

func main() {
	args := os.Args[1:]
	url := rpc.Testnet
	if len(args) >= 2 && args[0] == "-rpc" {
		url, args = args[1], args[2:]
	}
	if len(args) == 0 {
		fmt.Println(help)
		os.Exit(2)
	}
	if err := run(context.Background(), rpc.New(url), args); err != nil {
		fmt.Fprintln(os.Stderr, "failed:", err)
		os.Exit(1)
	}
}

func keys() (map[string]*submit.KeySigner, error) {
	f, err := os.Open(envFile)
	if err != nil {
		return nil, fmt.Errorf("no %s here: run testkeys first", envFile)
	}
	defer f.Close()
	out := map[string]*submit.KeySigner{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		name, found := strings.CutPrefix(k, "SESSION_")
		name, found2 := strings.CutSuffix(name, "_SECRET")
		if !ok || !found || !found2 {
			continue
		}
		s, err := submit.NewKeySigner(v)
		if err != nil {
			return nil, fmt.Errorf("the key of %s is not valid", name)
		}
		out[strings.ToLower(name)] = s
	}
	return out, sc.Err()
}

func signer(name string) (*submit.KeySigner, error) {
	all, err := keys()
	if err != nil {
		return nil, err
	}
	s, ok := all[strings.ToLower(name)]
	if !ok {
		return nil, fmt.Errorf("no key for %q", name)
	}
	return s, nil
}

func run(ctx context.Context, c *rpc.Client, a []string) error {
	need := func(n int) error {
		if len(a) < n {
			return errors.New("too few arguments; see usage")
		}
		return nil
	}
	switch a[0] {
	case "addresses":
		all, err := keys()
		if err != nil {
			return err
		}
		for n, s := range all {
			fmt.Println(n, s.Address())
		}
	case "call":
		if err := need(5); err != nil {
			return err
		}
		return call(ctx, c, a[1], a[2], a[3], a[4])
	case "upload":
		if err := need(3); err != nil {
			return err
		}
		return upload(ctx, c, a[1], a[2])
	case "prepare":
		if err := need(5); err != nil {
			return err
		}
		return prepare(ctx, c, a[1], a[2], a[3], a[4])
	case "create-clan", "create-votes":
		if err := need(7); err != nil {
			return err
		}
		return create(ctx, c, a)
	case "needs", "sign", "attach", "attach-passkey", "send":
		if err := need(2); err != nil {
			return err
		}
		return pending(ctx, c, a)
	default:
		fmt.Println(help)
		return errors.New("no such command")
	}
	return nil
}

func call(ctx context.Context, c *rpc.Client, name, contract, fn, js string,
) error {
	s, err := signer(name)
	if err != nil {
		return err
	}
	var in []any
	if err := json.Unmarshal([]byte(js), &in); err != nil {
		return fmt.Errorf("the arguments are not a JSON list: %w", err)
	}
	args, err := chain.Args(fn, in)
	if err != nil {
		return err
	}
	hf, err := submit.Invoke(contract, fn, args)
	if err != nil {
		return err
	}
	return finish(ctx, c, s, hf)
}

// prepare writes a call that other accounts must approve too.
func prepare(ctx context.Context, c *rpc.Client, name, contract, fn,
	js string,
) error {
	s, err := signer(name)
	if err != nil {
		return err
	}
	var in []any
	if err := json.Unmarshal([]byte(js), &in); err != nil {
		return fmt.Errorf("the arguments are not a JSON list: %w", err)
	}
	args, err := chain.Args(fn, in)
	if err != nil {
		return err
	}
	hf, err := submit.Invoke(contract, fn, args)
	if err != nil {
		return err
	}
	p, err := submit.Prepare(ctx, c, submit.Testnet, s.Address(), hf)
	if err != nil {
		return err
	}
	if err := p.Save("create.json"); err != nil {
		return err
	}
	fmt.Println("prepared in create.json")
	return show(p)
}

// finish prepares a call that only the payer approves, and sends it.
func finish(
	ctx context.Context, c *rpc.Client, s *submit.KeySigner,
	hf xdr.HostFunction,
) error {
	p, err := submit.Prepare(ctx, c, submit.Testnet, s.Address(), hf)
	if err != nil {
		return err
	}
	if _, err := p.Sign(s); err != nil {
		return err
	}
	o, err := p.Send(ctx, c, s)
	if err != nil {
		return err
	}
	fmt.Println("done in ledger", o.Ledger)
	return nil
}

func upload(ctx context.Context, c *rpc.Client, name, file string) error {
	s, err := signer(name)
	if err != nil {
		return err
	}
	wasm, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := finish(ctx, c, s, submit.Upload(wasm)); err != nil {
		return err
	}
	h := submit.WasmHash(wasm)
	fmt.Println("code hash", hex.EncodeToString(h[:]))
	return nil
}

func hash32(s string) ([32]byte, error) {
	var out [32]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return out, errors.New("not 64 hex digits")
	}
	copy(out[:], b)
	return out, nil
}

func create(ctx context.Context, c *rpc.Client, a []string) error {
	s, err := signer(a[1])
	if err != nil {
		return err
	}
	code, err := hash32(a[2])
	if err != nil {
		return err
	}
	salt, err := hash32(a[3])
	if err != nil {
		return err
	}
	var args []xdr.ScVal
	if a[0] == "create-clan" {
		args, err = clanArgs(a[4], a[5:])
	} else {
		args, err = votesArgs(a[4], a[5:])
	}
	if err != nil {
		return err
	}
	hf, err := submit.Create(s.Address(), salt, code, args)
	if err != nil {
		return err
	}
	id, err := submit.ContractID(submit.Testnet, s.Address(), salt)
	if err != nil {
		return err
	}
	p, err := submit.Prepare(ctx, c, submit.Testnet, s.Address(), hf)
	if err != nil {
		return err
	}
	if err := p.Save("create.json"); err != nil {
		return err
	}
	fmt.Println("prepared in create.json; the contract will be", id)
	return show(p)
}

func clanArgs(charter string, founders []string) ([]xdr.ScVal, error) {
	if len(founders) < 3 {
		return nil, errors.New("a clan needs three founders")
	}
	var list []xdr.ScVal
	for _, f := range founders {
		v, err := scv.Addr(f)
		if err != nil {
			return nil, err
		}
		list = append(list, v)
	}
	ch, err := scv.Bytes(charter, 32)
	if err != nil {
		return nil, err
	}
	return []xdr.ScVal{scv.Vec(list...), ch}, nil
}

// votesArgs are the first clan's counting rules, the same as the ones the
// demo runs on; the clan itself counts and carries out the decisions.
func votesArgs(clanID string, n []string) ([]xdr.ScVal, error) {
	if len(n) != 3 {
		return nil, errors.New("window, reveal time and small-clan size")
	}
	var v [3]int64
	for i, s := range n {
		x, err := strconv.ParseInt(s, 10, 64)
		if err != nil || x < 1 {
			return nil, errors.New("not a positive number")
		}
		v[i] = x
	}
	cl, err := scv.Addr(clanID)
	if err != nil {
		return nil, err
	}
	rules := scv.Map(map[string]xdr.ScVal{
		"rule":  chain.Rule("Majority", 50, 2),
		"heavy": chain.Rule("TwoThirds", 60, 3),
		"order": chain.Rule("Order", 50, 2),
	})
	return []xdr.ScVal{cl, cl, scv.U64(v[0]), scv.U64(v[1]),
		scv.U32(int(v[2])), rules}, nil
}

func show(p *submit.Pending) error {
	n, err := p.Needs()
	if err != nil {
		return err
	}
	if len(n) == 0 {
		fmt.Println("no approval is missing")
	}
	for _, x := range n {
		fmt.Printf("needs %s  approves %s  until ledger %d\n", x.Account,
			x.Hash, x.Expires)
	}
	return nil
}

func pending(ctx context.Context, c *rpc.Client, a []string) error {
	p, err := submit.Load(a[1])
	if err != nil {
		return err
	}
	switch a[0] {
	case "needs":
		return show(p)
	case "sign":
		if len(a) < 3 {
			return errors.New("sign FILE NAME")
		}
		s, err := signer(a[2])
		if err != nil {
			return err
		}
		k, err := p.Sign(s)
		if err != nil {
			return err
		}
		fmt.Println("signed", k, "part(s)")
	case "attach":
		if len(a) < 4 {
			return errors.New("attach FILE ACCOUNT SIGNATURE")
		}
		k, err := p.Attach(a[2], a[3])
		if err != nil {
			return err
		}
		fmt.Println("put in", k, "part(s)")
	case "attach-passkey":
		if len(a) < 4 {
			return errors.New("attach-passkey FILE ACCOUNT ANSWER")
		}
		raw, err := os.ReadFile(a[3])
		if err != nil {
			return err
		}
		answer, err := submit.ParsePasskey(string(raw))
		if err != nil {
			return err
		}
		k, err := p.AttachPasskey(a[2], answer)
		if err != nil {
			return err
		}
		if k == 0 {
			return errors.New("that account has no approval to give here")
		}
		fmt.Println("put in", k, "part(s)")
	case "send":
		if len(a) < 3 {
			return errors.New("send FILE NAME")
		}
		s, err := signer(a[2])
		if err != nil {
			return err
		}
		o, err := p.Send(ctx, c, s)
		if err != nil {
			return err
		}
		fmt.Println("done in ledger", o.Ledger)
		return nil
	}
	return p.Save(a[1])
}
