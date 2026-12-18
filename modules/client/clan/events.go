package clan

import (
	"errors"
	"fmt"

	"github.com/interlinked-project/clan/votes/modules/client/scval"
)

// ErrNotOurs means an event is not one the clan contract emits.
var ErrNotOurs = errors.New("not an event of the clan contract")

// Event is one thing the clan contract announced. Kind is joined, left,
// invited, withdrawn, roles, charter or applied.
type Event struct {
	Kind        string
	Member      string // joined, left, roles
	Invitee     string // invited, withdrawn
	Sponsor     string // joined, invited, withdrawn
	Removed     bool   // left: by a decision of the clan
	Roles       int    // roles: the bits, see RoleNames
	Version     int    // charter
	Fingerprint string // charter, in hex
	ID          int    // applied: the decision that was carried out
}

// DecodeEvent reads an event as the RPC gives it: the topics and the value,
// each as base64 XDR. It returns ErrNotOurs for an event of anything else.
func DecodeEvent(topics []string, value string) (Event, error) {
	if len(topics) != 2 {
		return Event{}, ErrNotOurs
	}
	name, err := scval.Decode(topics[0])
	if err != nil {
		return Event{}, errors.Join(ErrNotOurs, err)
	}
	topic, err := scval.Decode(topics[1])
	if err != nil {
		return Event{}, err
	}
	data, err := scval.Decode(value)
	if err != nil {
		return Event{}, err
	}
	m, _ := data.(map[string]any)
	e := Event{}
	switch name {
	case "joined":
		e.Member, e.Sponsor = text(topic), text(m["sponsor"])
	case "left":
		e.Member = text(topic)
		e.Removed, _ = m["removed"].(bool)
	case "invited", "withdrawn":
		e.Invitee, e.Sponsor = text(topic), text(m["sponsor"])
	case "roles":
		e.Member, e.Roles = text(topic), number(m["roles"])
	case "charter":
		e.Version, e.Fingerprint = number(topic), text(m["fingerprint"])
	case "applied":
		e.ID = number(topic)
	default:
		return Event{}, ErrNotOurs
	}
	e.Kind = name.(string)
	if (e.Kind == "joined" || e.Kind == "invited") && e.Sponsor == "" {
		return Event{}, fmt.Errorf("the %s event has no sponsor", e.Kind)
	}
	return e, nil
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func number(v any) int {
	n, _ := v.(int64)
	return int(n)
}
