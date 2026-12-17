// Package clan is the client of the clan contract: who the members are,
// what roles they hold and what the charter says.
package clan

import "context"

// The roles a member can hold, as the API names them.
const (
	Partner  = "partner"
	Agent    = "agent"
	Operator = "operator"
)

// Role bits, as the contract keeps them.
const (
	PartnerBit  = 1
	AgentBit    = 2
	OperatorBit = 4
)

// RoleNames turns the contract's bits into names.
func RoleNames(bits int) []string {
	names := []string{}
	for _, r := range []struct {
		bit  int
		name string
	}{{PartnerBit, Partner}, {AgentBit, Agent}, {OperatorBit, Operator}} {
		if bits&r.bit != 0 {
			names = append(names, r.name)
		}
	}
	return names
}

// RoleBit is the bit of a role name, 0 for a name that is not a role.
func RoleBit(name string) int {
	switch name {
	case Partner:
		return PartnerBit
	case Agent:
		return AgentBit
	case Operator:
		return OperatorBit
	}
	return 0
}

// Charter is the text members signed, by version and fingerprint.
type Charter struct {
	Version     int    `json:"version"`
	Fingerprint string `json:"fingerprint"` // in hex
}

// Info is what the clan contract says about itself.
type Info struct {
	Charter     Charter `json:"charter"`
	Members     int     `json:"members"`
	TotalWeight int     `json:"total_weight"`
	// Votes is the votes contract the clan counts its decisions with.
	Votes string `json:"votes"`
}

// Member is one membership.
type Member struct {
	Account string   `json:"account"`
	Sponsor string   `json:"sponsor"`
	Since   int64    `json:"since"`
	Roles   []string `json:"roles"`
	// Standing is the one role a decision of the clan gave the member, or
	// empty. Only it carries weight; a role a member declares does not.
	Standing string `json:"standing"`
	Weight   int    `json:"weight"`
	Charter  int    `json:"charter"` // the version they signed
}

// Invitation is an open invitation.
type Invitation struct {
	Invitee string `json:"invitee"`
	Sponsor string `json:"sponsor"`
	At      int64  `json:"at"`
}

// Ledger reads the clan contract.
type Ledger interface {
	Info(ctx context.Context) (Info, error)
	// Member says false when the account is not a member.
	Member(ctx context.Context, who string) (Member, bool, error)
	// Members lists the accounts. The contract keeps no list: an
	// implementation builds it from the contract's events.
	Members(ctx context.Context) ([]string, error)
	// Invitations lists the invitations that are open. The contract keeps
	// no list either: it is built from the invited, withdrawn and joined
	// events.
	Invitations(ctx context.Context) ([]Invitation, error)
}
