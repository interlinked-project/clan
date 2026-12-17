package fake

import "github.com/stellar/go/keypair"

// Address is a valid account address made from a number, the same every
// time, for demos and tests.
func Address(n byte) string {
	var seed [32]byte
	seed[0], seed[31] = n, 1
	kp, err := keypair.FromRawSeed(seed)
	if err != nil {
		panic(err)
	}
	return kp.Address()
}
