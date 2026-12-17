// Package submit builds, signs and sends calls of contracts. A call that
// needs the approval of several accounts, such as making a clan with
// three founders, is built once; each account signs its own part, by a key
// held here or by something outside, and the parts are put together.
package submit

import (
	"context"
	"crypto/sha256"
	"errors"

	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/stellar/go/strkey"
	"github.com/stellar/go/txnbuild"
	"github.com/stellar/go/xdr"
)

// Testnet is the passphrase that names the test network.
const Testnet = "Test SDF Network ; September 2015"

// Invoke is the host function that calls one function of a contract.
func Invoke(
	contract, fn string, args []xdr.ScVal,
) (xdr.HostFunction, error) {
	raw, err := strkey.Decode(strkey.VersionByteContract, contract)
	if err != nil {
		return xdr.HostFunction{}, err
	}
	var id xdr.ContractId
	copy(id[:], raw)
	return xdr.HostFunction{
		Type: xdr.HostFunctionTypeHostFunctionTypeInvokeContract,
		InvokeContract: &xdr.InvokeContractArgs{
			ContractAddress: xdr.ScAddress{
				Type:       xdr.ScAddressTypeScAddressTypeContract,
				ContractId: &id},
			FunctionName: xdr.ScSymbol(fn),
			Args:         args,
		}}, nil
}

// Upload is the host function that stores a contract's code.
func Upload(wasm []byte) xdr.HostFunction {
	return xdr.HostFunction{
		Type: xdr.HostFunctionTypeHostFunctionTypeUploadContractWasm,
		Wasm: &wasm,
	}
}

// WasmHash is the name the ledger gives code once it is stored.
func WasmHash(wasm []byte) [32]byte { return sha256.Sum256(wasm) }

func preimage(deployer xdr.ScAddress, salt [32]byte) xdr.ContractIdPreimage {
	return xdr.ContractIdPreimage{
		Type: xdr.ContractIdPreimageTypeContractIdPreimageFromAddress,
		FromAddress: &xdr.ContractIdPreimageFromAddress{
			Address: deployer, Salt: xdr.Uint256(salt)}}
}

// Create is the host function that makes a contract from stored code, with
// the arguments its constructor takes. The accounts the constructor asks
// for the approval of must sign (see Pending).
func Create(
	deployer string, salt, wasm [32]byte, args []xdr.ScVal,
) (xdr.HostFunction, error) {
	d, err := addr(deployer)
	if err != nil {
		return xdr.HostFunction{}, err
	}
	return xdr.HostFunction{
		Type: xdr.HostFunctionTypeHostFunctionTypeCreateContractV2,
		CreateContractV2: &xdr.CreateContractArgsV2{
			ContractIdPreimage: preimage(d, salt),
			Executable: xdr.ContractExecutable{
				Type:     xdr.ContractExecutableTypeContractExecutableWasm,
				WasmHash: (*xdr.Hash)(&wasm)},
			ConstructorArgs: args,
		}}, nil
}

// ContractID is the address a contract made by Create will have, known
// before it is made: it depends on the network, the deployer and the salt.
func ContractID(
	passphrase, deployer string, salt [32]byte,
) (string, error) {
	d, err := addr(deployer)
	if err != nil {
		return "", err
	}
	p := xdr.HashIdPreimage{
		Type: xdr.EnvelopeTypeEnvelopeTypeContractId,
		ContractId: &xdr.HashIdPreimageContractId{
			NetworkId:          xdr.Hash(sha256.Sum256([]byte(passphrase))),
			ContractIdPreimage: preimage(d, salt)}}
	raw, err := p.MarshalBinary()
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(raw)
	return strkey.Encode(strkey.VersionByteContract, h[:])
}

func addr(s string) (xdr.ScAddress, error) {
	id, err := xdr.AddressToAccountId(s)
	if err != nil {
		return xdr.ScAddress{}, err
	}
	return xdr.ScAddress{
		Type: xdr.ScAddressTypeScAddressTypeAccount, AccountId: &id}, nil
}

// Sequence is the number of the account's last transaction.
func Sequence(
	ctx context.Context, c *rpc.Client, account string,
) (int64, error) {
	id, err := xdr.AddressToAccountId(account)
	if err != nil {
		return 0, err
	}
	key, err := xdr.LedgerKey{
		Type:    xdr.LedgerEntryTypeAccount,
		Account: &xdr.LedgerKeyAccount{AccountId: id}}.MarshalBinaryBase64()
	if err != nil {
		return 0, err
	}
	var out struct {
		Entries []struct {
			XDR string `json:"xdr"`
		} `json:"entries"`
	}
	err = c.Call(ctx, "getLedgerEntries",
		map[string]any{"keys": []string{key}}, &out)
	if err != nil {
		return 0, err
	}
	if len(out.Entries) == 0 {
		return 0, errors.New("the account does not exist on the network")
	}
	var d xdr.LedgerEntryData
	if err := xdr.SafeUnmarshalBase64(out.Entries[0].XDR, &d); err != nil {
		return 0, err
	}
	if d.Account == nil {
		return 0, errors.New("not an account")
	}
	return int64(d.Account.SeqNum), nil
}

// tx puts a host function, its approvals and its resources in one
// transaction. fee is what the network is paid, apart from the base fee.
func tx(
	source string, seq int64, hf xdr.HostFunction,
	auth []xdr.SorobanAuthorizationEntry, data *xdr.SorobanTransactionData,
	fee int64,
) (*txnbuild.Transaction, error) {
	op := &txnbuild.InvokeHostFunction{
		HostFunction: hf, Auth: auth, SourceAccount: source}
	if data != nil {
		op.Ext = xdr.TransactionExt{V: 1, SorobanData: data}
	}
	return txnbuild.NewTransaction(txnbuild.TransactionParams{
		SourceAccount: &txnbuild.SimpleAccount{
			AccountID: source, Sequence: seq},
		IncrementSequenceNum: true,
		Operations:           []txnbuild.Operation{op},
		BaseFee:              100 + fee,
		Preconditions: txnbuild.Preconditions{
			TimeBounds: txnbuild.NewTimeout(300)},
	})
}

// Unsigned is a transaction for one call, as base64 XDR, with no approvals
// and no signature. It is only good for asking the RPC what the call would
// do.
func Unsigned(
	source string, seq int64, hf xdr.HostFunction,
) (string, error) {
	t, err := tx(source, seq, hf, nil, nil, 0)
	if err != nil {
		return "", err
	}
	return t.Base64()
}
