// Package entry is the clan's entry record: who serves the clan and where.
//
// The record is not a new place. The clan contract holds one pointer (its
// `entry`), the address of a CMS contract. The CMS contract already names
// operators (`operators`) and keeps text configuration; the clan's record
// is read from those two, so the clan keeps no operator list of its own.
// The CMS config keys the clan uses are the Key constants below.
package entry

import "context"

// The CMS config keys of a clan's entry record. An operator's URL is kept
// under OperatorURL plus its account.
const (
	OperatorURL = "operator_url:"
	Name        = "clan_name"
	Info        = "clan_info"
	Listed      = "clan_listed"
)

// Operator is one who serves the clan.
type Operator struct {
	Account string `json:"account"`
	URL     string `json:"url"`
}

// Record is what the ledger says about how to reach a clan.
type Record struct {
	// CMS is the contract the clan's entry points at.
	CMS       string     `json:"cms"`
	Name      string     `json:"name,omitempty"`
	Votes     string     `json:"votes"`
	Info      string     `json:"info,omitempty"` // fingerprint, in hex
	Listed    bool       `json:"listed"`
	Operators []Operator `json:"operators"`
}

// Names says whether the record names the operator account.
func (r Record) Names(account string) bool {
	for _, o := range r.Operators {
		if o.Account == account {
			return true
		}
	}
	return false
}

// Source reads the entry record of one clan. The second value is false
// when the clan has not named an entry yet.
type Source interface {
	Entry(ctx context.Context) (Record, bool, error)
}
