package api

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/interlinked-project/clan/modules/client/clan"
)

// Request is what a member wants to do. Which fields matter depends on Do.
type Request struct {
	Account     string   `json:"account"`
	Do          string   `json:"do"`
	Invitee     string   `json:"invitee,omitempty"`
	Version     int      `json:"version,omitempty"`
	Role        string   `json:"role,omitempty"`
	ID          int      `json:"id,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	Items       []string `json:"items,omitempty"`
	Subject     string   `json:"subject,omitempty"`
	// Opens is when voting opens (may be in the past); Ends when it
	// finishes. Both are seconds, and both are needed to propose.
	Opens   *int64  `json:"opens,omitempty"`
	Ends    int64   `json:"ends,omitempty"`
	Hash    string  `json:"hash,omitempty"`
	Amounts []int32 `json:"amounts,omitempty"`
	Salt    string  `json:"salt,omitempty"`
	Action  *Action `json:"action,omitempty"`
}

// Action is what a passed decision does. Type is grant_role, revoke_role,
// set_role_weight, remove, set_rule or charter.
type Action struct {
	Type        string `json:"type"`
	Who         string `json:"who,omitempty"`
	Role        string `json:"role,omitempty"`
	Weight      int    `json:"weight,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Threshold   string `json:"threshold,omitempty"`
	QuorumPct   int    `json:"quorum_pct,omitempty"`
	MinMembers  int    `json:"min_members,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Call is one call of a contract.
type Call struct {
	Contract string `json:"contract"`
	Function string `json:"function"`
	Args     []any  `json:"args"`
}

var errNeed = errors.New("missing or wrong field")

func need(ok bool, field string) error {
	if !ok {
		return fmt.Errorf("%w: %s", errNeed, field)
	}
	return nil
}

func isHex32(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32
}

// plain checks a request and says what it would do, in plain words, and
// which call it is. The member reads the words before signing: they come
// from the call itself, not from anything the operator adds.
func (s *Services) plain(r Request) (Call, string, error) {
	if err := need(r.Account != "", "account"); err != nil {
		return Call{}, "", err
	}
	clan := func(fn string, args ...any) Call {
		return Call{s.ClanID, fn, append([]any{r.Account}, args...)}
	}
	votes := func(fn string, args ...any) Call {
		return Call{s.VotesID, fn, append([]any{r.Account}, args...)}
	}
	switch r.Do {
	case "invite":
		if err := need(r.Invitee != "", "invitee"); err != nil {
			return Call{}, "", err
		}
		return clan("invite", r.Invitee), fmt.Sprintf(
			"Invite %s to the clan. You vouch for them. You may have two "+
				"invitations open.", r.Invitee), nil
	case "withdraw":
		if err := need(r.Invitee != "", "invitee"); err != nil {
			return Call{}, "", err
		}
		return clan("withdraw", r.Invitee), fmt.Sprintf(
			"Take back your invitation to %s.", r.Invitee), nil
	case "accept":
		if err := need(r.Version > 0, "version"); err != nil {
			return Call{}, "", err
		}
		return clan("accept", r.Version), fmt.Sprintf(
			"Join the clan. You sign that you accept charter version %d.",
			r.Version), nil
	case "publish":
		if err := need(isHex32(r.Fingerprint), "fingerprint"); err != nil {
			return Call{}, "", err
		}
		return clan("prove", r.Fingerprint), fmt.Sprintf(
			"Publish a file with the fingerprint %s. Nothing is recorded "+
				"on the ledger: you only show that you are a member.",
			r.Fingerprint), nil
	case "leave":
		return clan("leave"), "Leave the clan now. Nobody can stop you, and " +
			"your votes in open proposals no longer count.", nil
	case "declare", "drop_role":
		if err := need(r.Role == "partner" || r.Role == "agent" ||
			(r.Do == "drop_role" && r.Role == "operator"), "role"); err != nil {
			return Call{}, "", err
		}
		art := "a"
		if r.Role == "agent" || r.Role == "operator" {
			art = "an"
		}
		if r.Do == "drop_role" {
			return clan(r.Do, r.Role), fmt.Sprintf(
				"Stop being %s %s.", art, r.Role), nil
		}
		return clan(r.Do, r.Role), fmt.Sprintf("Say that you are %s %s. "+
			"A role you say yourself adds no weight to your vote.",
			art, r.Role), nil
	case "propose":
		return s.proposeCall(r, votes)
	case "commit":
		if err := need(isHex32(r.Hash), "hash"); err != nil {
			return Call{}, "", err
		}
		return votes("commit", r.ID, r.Hash), fmt.Sprintf(
			"Put a hidden ballot on proposal %d. Only a fingerprint goes on "+
				"the ledger; nobody can read your ballot until you show it. "+
				"You may replace it until the voting time ends.", r.ID), nil
	case "reveal":
		if err := need(isHex32(r.Salt), "salt"); err != nil {
			return Call{}, "", err
		}
		return votes("reveal", r.ID, r.Amounts, r.Salt), fmt.Sprintf(
			"Show your ballot on proposal %d: %s. It becomes public. A ballot "+
				"not shown counts for nothing.", r.ID,
			amountWords(r.Amounts)), nil
	case "finish":
		return votes("finish", r.ID), fmt.Sprintf(
			"Count proposal %d now that the reveal time is over.", r.ID), nil
	case "apply":
		return s.applyCall(r)
	}
	return Call{}, "", fmt.Errorf("%w: do", errNeed)
}

func amountWords(a []int32) string {
	if len(a) == 0 {
		return "you abstain"
	}
	parts := make([]string, len(a))
	for i, x := range a {
		parts[i] = fmt.Sprintf("item %d: %+.2f", i, float64(x)/100)
	}
	return strings.Join(parts, ", ") + " (in whole weights)"
}

func (s *Services) proposeCall(
	r Request, votes func(string, ...any) Call,
) (Call, string, error) {
	if err := need(r.Kind != "", "kind"); err != nil {
		return Call{}, "", err
	}
	if err := need(isHex32(r.Fingerprint), "fingerprint"); err != nil {
		return Call{}, "", err
	}
	if err := need(r.Opens != nil, "opens"); err != nil {
		return Call{}, "", err
	}
	if err := need(r.Ends > *r.Opens, "ends"); err != nil {
		return Call{}, "", err
	}
	n := len(r.Items)
	if err := need(n >= 1 && n <= 16, "items"); err != nil {
		return Call{}, "", err
	}
	for _, it := range r.Items {
		if err := need(isHex32(it), "items"); err != nil {
			return Call{}, "", err
		}
	}
	words := fmt.Sprintf("Open a %q proposal with %d item(s). The text "+
		"members read has fingerprint %s.", r.Kind, len(r.Items),
		r.Fingerprint[:12])
	words += fmt.Sprintf(" Voting opens at %d and finishes at %d "+
		"(seconds).", *r.Opens, r.Ends)
	if r.Subject != "" {
		words += fmt.Sprintf(" It is about %s, who cannot vote on it.",
			r.Subject)
	}
	return votes("propose", r.Kind, r.Fingerprint, r.Items, r.Subject,
		*r.Opens, r.Ends), words, nil
}

func (s *Services) applyCall(r Request) (Call, string, error) {
	a := r.Action
	if err := need(a != nil, "action"); err != nil {
		return Call{}, "", err
	}
	var what string
	switch a.Type {
	case "grant_role", "revoke_role":
		if err := need(clan.RoleBit(a.Role) != 0, "action.role"); err != nil {
			return Call{}, "", err
		}
		if a.Type == "grant_role" {
			what = fmt.Sprintf("give the %s role to %s. It weighs what the "+
				"clan set for that role", a.Role, a.Who)
		} else {
			what = fmt.Sprintf("take the %s role from %s", a.Role, a.Who)
		}
	case "set_role_weight":
		ok := clan.RoleBit(a.Role) != 0 && a.Weight >= 1 && a.Weight <= 100
		if err := need(ok, "action.role and weight (1 to 100)"); err != nil {
			return Call{}, "", err
		}
		what = fmt.Sprintf("make a member who holds the %s role weigh %d",
			a.Role, a.Weight)
	case "remove":
		what = "remove " + a.Who + " from the clan"
	case "set_rule":
		what = fmt.Sprintf("set the rule of %q decisions to %s, quorum %d%%, "+
			"at least %d members", a.Kind, a.Threshold, a.QuorumPct,
			a.MinMembers)
	case "charter":
		what = "put in a new charter (" + short(a.Fingerprint) + ")"
	default:
		return Call{}, "", fmt.Errorf("%w: action.type", errNeed)
	}
	return Call{s.ClanID, "apply", []any{r.Account, r.ID, a}},
		fmt.Sprintf("Carry out what proposal %d decided: %s. It runs only "+
			"if exactly this was voted on, under the right kind of decision, "+
			"and only once.", r.ID, what), nil
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
