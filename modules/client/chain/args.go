// Package chain reads the clan and Votes contracts on a network and sends
// calls to them.
package chain

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/stellar/go/xdr"
)

// Args turns the arguments of a call, as the API gives them, into the
// values the contract takes. fn is the contract's function. The account
// the API puts first is dropped for the functions that take none.
func Args(fn string, in []any) ([]xdr.ScVal, error) {
	// what each function takes, one letter for each argument:
	// a address, n number (u32), t u64, k symbol, h 32 bytes, l list of 32
	// bytes, o option of address, i list of i32, r role by name,
	// x clan action
	shape := map[string]string{
		"invite": "aa", "withdraw": "aa", "accept": "an", "leave": "a",
		"prove":   "ah",
		"declare": "ar", "drop_role": "ar", "apply": "anx",
		"bind_votes": "a",
		"propose":    "akhlott", "commit": "anh", "reveal": "anih",
		"finish": "n",
	}
	sh, ok := shape[fn]
	if !ok {
		return nil, fmt.Errorf("no such function: %s", fn)
	}
	if fn == "finish" && len(in) == 2 { // the API puts the account first
		in = in[1:]
	}
	if len(in) != len(sh) {
		return nil, fmt.Errorf("%s takes %d arguments, got %d", fn, len(sh),
			len(in))
	}
	out := make([]xdr.ScVal, 0, len(in))
	for i, c := range sh {
		raw, err := json.Marshal(in[i])
		if err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		x, err := one(byte(c), v)
		if err != nil {
			return nil, fmt.Errorf("%s, argument %d: %w", fn, i+1, err)
		}
		out = append(out, x)
	}
	return out, nil
}

func one(kind byte, v any) (xdr.ScVal, error) {
	s, _ := v.(string)
	n, isNum := v.(float64)
	switch kind {
	case 'a':
		return scv.Addr(s)
	case 'n':
		if !isNum || n < 0 || n != float64(int64(n)) {
			return xdr.ScVal{}, errors.New("not a whole number")
		}
		return scv.U32(int(n)), nil
	case 't':
		if !isNum || n < 0 || n != float64(int64(n)) {
			return xdr.ScVal{}, errors.New("not a whole number")
		}
		return scv.U64(int64(n)), nil
	case 'k':
		return scv.Sym(s), nil
	case 'h':
		return scv.Bytes(s, 32)
	case 'r':
		bit := clan.RoleBit(s)
		if bit == 0 {
			return xdr.ScVal{}, errors.New("not a role")
		}
		return scv.U32(bit), nil
	case 'o':
		if v == nil {
			return scv.Void(), nil
		}
		return scv.Addr(s)
	case 'l', 'i':
		list, ok := v.([]any)
		if !ok {
			return xdr.ScVal{}, errors.New("not a list")
		}
		items := make([]xdr.ScVal, 0, len(list))
		for _, e := range list {
			var x xdr.ScVal
			var err error
			if kind == 'l' {
				x, err = one('h', e)
			} else if f, ok := e.(float64); ok {
				x = scv.I32(int(f))
			} else {
				err = errors.New("not a number")
			}
			if err != nil {
				return xdr.ScVal{}, err
			}
			items = append(items, x)
		}
		return scv.Vec(items...), nil
	case 'x':
		m, ok := v.(map[string]any)
		if !ok {
			return xdr.ScVal{}, errors.New("not an action")
		}
		return action(m)
	}
	return xdr.ScVal{}, errors.New("no such kind of value")
}

// action makes the clan's Action value from the API's.
func action(m map[string]any) (xdr.ScVal, error) {
	typ, _ := m["type"].(string)
	who, _ := m["who"].(string)
	role, _ := m["role"].(string)
	switch typ {
	case "grant_role", "revoke_role":
		bit := clan.RoleBit(role)
		a, err := scv.Addr(who)
		if bit == 0 || err != nil {
			return xdr.ScVal{}, errors.New("a role and a member are needed")
		}
		name := map[string]string{"grant_role": "GrantRole",
			"revoke_role": "RevokeRole"}[typ]
		return scv.Variant(name, scv.U32(bit), a), nil
	case "remove":
		a, err := scv.Addr(who)
		if err != nil {
			return xdr.ScVal{}, err
		}
		return scv.Variant("Remove", a), nil
	case "set_role_weight":
		w, _ := m["weight"].(float64)
		bit := clan.RoleBit(role)
		if bit == 0 || w < 1 || w > 100 {
			return xdr.ScVal{}, errors.New("a role and a weight are needed")
		}
		return scv.Variant("SetRoleWeight", scv.U32(bit), scv.U32(int(w))),
			nil
	case "set_rule":
		kind, _ := m["kind"].(string)
		th, _ := m["threshold"].(string)
		q, _ := m["quorum_pct"].(float64)
		mm, _ := m["min_members"].(float64)
		name, ok := Thresholds[th]
		if kind == "" || !ok {
			return xdr.ScVal{}, errors.New("a kind and a threshold are needed")
		}
		return scv.Variant("SetRule", scv.Sym(kind),
			Rule(name, int(q), int(mm))), nil
	case "charter":
		fp, _ := m["fingerprint"].(string)
		h, err := scv.Bytes(fp, 32)
		if err != nil {
			return xdr.ScVal{}, err
		}
		return scv.Variant("Charter", h), nil
	case "set_entry":
		e, _ := m["entry"].(string)
		if e == "" || e[0] != 'C' {
			return xdr.ScVal{}, errors.New("a contract address is needed")
		}
		a, err := scv.Addr(e)
		if err != nil {
			return xdr.ScVal{}, err
		}
		return scv.Variant("SetEntry", a), nil
	}
	return xdr.ScVal{}, errors.New("no such action")
}

// Thresholds are the API's names of the contract's thresholds.
var Thresholds = map[string]string{
	"majority": "Majority", "two_thirds": "TwoThirds", "all": "All",
	"order": "Order",
}

// Rule makes the contract's rule value. threshold is the contract's name.
func Rule(threshold string, quorum, min int) xdr.ScVal {
	return scv.Map(map[string]xdr.ScVal{
		"threshold":   scv.Variant(threshold),
		"quorum_pct":  scv.U32(quorum),
		"min_members": scv.U32(min),
	})
}
