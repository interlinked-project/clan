// Package scval reads the values the ledger gives back, as base64 XDR, into
// plain Go values. The RPC's events and call answers use it.
package scval

import (
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/stellar/go/xdr"
)

// Decode turns one base64 XDR value into a Go value: numbers as int64
// (unsigned ones too, when they fit), text and symbols as string, bytes
// as lower-case hex, addresses as G… or C… strings, lists as []any, maps
// with symbol or text keys as map[string]any, nothing as nil.
func Decode(b64 string) (any, error) {
	var v xdr.ScVal
	if err := xdr.SafeUnmarshalBase64(b64, &v); err != nil {
		return nil, err
	}
	return Value(v)
}

// Value does the same for a value already read.
func Value(v xdr.ScVal) (any, error) {
	switch v.Type {
	case xdr.ScValTypeScvVoid:
		return nil, nil
	case xdr.ScValTypeScvBool:
		return bool(*v.B), nil
	case xdr.ScValTypeScvU32:
		return int64(*v.U32), nil
	case xdr.ScValTypeScvI32:
		return int64(*v.I32), nil
	case xdr.ScValTypeScvU64:
		return fit(uint64(*v.U64))
	case xdr.ScValTypeScvI64:
		return int64(*v.I64), nil
	case xdr.ScValTypeScvTimepoint:
		return fit(uint64(*v.Timepoint))
	case xdr.ScValTypeScvSymbol:
		return string(*v.Sym), nil
	case xdr.ScValTypeScvString:
		return string(*v.Str), nil
	case xdr.ScValTypeScvBytes:
		return hex.EncodeToString(*v.Bytes), nil
	case xdr.ScValTypeScvAddress:
		return v.Address.String()
	case xdr.ScValTypeScvVec:
		if v.Vec == nil || *v.Vec == nil {
			return []any{}, nil
		}
		out := make([]any, 0, len(**v.Vec))
		for _, item := range **v.Vec {
			x, err := Value(item)
			if err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, nil
	case xdr.ScValTypeScvMap:
		out := map[string]any{}
		if v.Map == nil || *v.Map == nil {
			return out, nil
		}
		for _, e := range **v.Map {
			k, err := Value(e.Key)
			if err != nil {
				return nil, err
			}
			name, ok := k.(string)
			if !ok {
				return nil, errors.New("a map key that is not a name")
			}
			x, err := Value(e.Val)
			if err != nil {
				return nil, err
			}
			out[name] = x
		}
		return out, nil
	}
	return nil, fmt.Errorf("a value of type %s is not read", v.Type)
}

func fit(n uint64) (any, error) {
	if n > 1<<63-1 {
		return nil, errors.New("a number too large")
	}
	return int64(n), nil
}
