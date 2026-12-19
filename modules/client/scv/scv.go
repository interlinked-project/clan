// Package scv makes the values the contracts take as arguments, in the
// form the ledger wants. It is the reverse of the scval package, which
// reads the values the ledger gives back.
package scv

import (
	"encoding/hex"
	"errors"
	"fmt"
	"sort"

	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

// Addr makes an address value of a G… account or a C… contract.
func Addr(s string) (xdr.ScVal, error) {
	a, err := Address(s)
	if err != nil {
		return xdr.ScVal{}, err
	}
	return xdr.ScVal{Type: xdr.ScValTypeScvAddress, Address: &a}, nil
}

// Address makes the address itself.
func Address(s string) (xdr.ScAddress, error) {
	if len(s) > 0 && s[0] == 'C' {
		raw, err := strkey.Decode(strkey.VersionByteContract, s)
		if err != nil {
			return xdr.ScAddress{}, err
		}
		var id xdr.ContractId
		copy(id[:], raw)
		return xdr.ScAddress{
			Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: &id}, nil
	}
	id, err := xdr.AddressToAccountId(s)
	if err != nil {
		return xdr.ScAddress{}, fmt.Errorf("not an address: %w", err)
	}
	return xdr.ScAddress{
		Type: xdr.ScAddressTypeScAddressTypeAccount, AccountId: &id}, nil
}

// U32 makes an unsigned 32-bit number.
func U32(n int) xdr.ScVal {
	v := xdr.Uint32(n)
	return xdr.ScVal{Type: xdr.ScValTypeScvU32, U32: &v}
}

// I32 makes a signed 32-bit number.
func I32(n int) xdr.ScVal {
	v := xdr.Int32(n)
	return xdr.ScVal{Type: xdr.ScValTypeScvI32, I32: &v}
}

// U64 makes an unsigned 64-bit number.
func U64(n int64) xdr.ScVal {
	v := xdr.Uint64(n)
	return xdr.ScVal{Type: xdr.ScValTypeScvU64, U64: &v}
}

// Sym makes a symbol.
func Sym(s string) xdr.ScVal {
	v := xdr.ScSymbol(s)
	return xdr.ScVal{Type: xdr.ScValTypeScvSymbol, Sym: &v}
}

// Bytes makes a byte string of the given length from hex.
func Bytes(h string, length int) (xdr.ScVal, error) {
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != length {
		return xdr.ScVal{}, errors.New("not a hex value of the right size")
	}
	return RawBytes(b), nil
}

// RawBytes makes a byte string.
func RawBytes(b []byte) xdr.ScVal {
	v := xdr.ScBytes(b)
	return xdr.ScVal{Type: xdr.ScValTypeScvBytes, Bytes: &v}
}

// Str makes a string value.
func Str(s string) xdr.ScVal {
	v := xdr.ScString(s)
	return xdr.ScVal{Type: xdr.ScValTypeScvString, Str: &v}
}

// Bool makes a true or false value.
func Bool(b bool) xdr.ScVal {
	return xdr.ScVal{Type: xdr.ScValTypeScvBool, B: &b}
}

// Void is the empty value; an option with nothing in it.
func Void() xdr.ScVal { return xdr.ScVal{Type: xdr.ScValTypeScvVoid} }

// Vec makes a list.
func Vec(items ...xdr.ScVal) xdr.ScVal {
	v := xdr.ScVec(items)
	p := &v
	return xdr.ScVal{Type: xdr.ScValTypeScvVec, Vec: &p}
}

// Variant makes a variant of an enum: its name, then what it carries.
func Variant(name string, with ...xdr.ScVal) xdr.ScVal {
	return Vec(append([]xdr.ScVal{Sym(name)}, with...)...)
}

// Map makes a map with symbol keys. The ledger wants the keys in order.
func Map(fields map[string]xdr.ScVal) xdr.ScVal {
	names := make([]string, 0, len(fields))
	for k := range fields {
		names = append(names, k)
	}
	sort.Strings(names)
	m := xdr.ScMap{}
	for _, k := range names {
		m = append(m, xdr.ScMapEntry{Key: Sym(k), Val: fields[k]})
	}
	p := &m
	return xdr.ScVal{Type: xdr.ScValTypeScvMap, Map: &p}
}
