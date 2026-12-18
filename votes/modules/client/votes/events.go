package votes

import (
	"errors"
	"fmt"

	"github.com/interlinked-project/clan/votes/modules/client/scval"
)

// ErrNotOurs means an event is not one the votes contract emits.
var ErrNotOurs = errors.New("not an event of the votes contract")

// Event is one thing the votes contract announced. Kind is proposed,
// committed, revealed, counted or executed; the other fields are set for
// the kinds that carry them.
type Event struct {
	Kind       string
	ID         int
	Member     string  // committed, revealed
	Hash       string  // committed: the fingerprint, in hex
	Amounts    []int32 // revealed: empty means abstained
	ProposalOf string  // proposed: the kind of decision
	Opens      int64   // proposed
	Ends       int64   // proposed
	RevealEnds int64   // proposed
	Passed     bool    // counted
}

// DecodeEvent reads an event as the RPC gives it: the topics and the value,
// each as base64 XDR. It returns ErrNotOurs for an event of anything else.
func DecodeEvent(topics []string, value string) (Event, error) {
	t, err := decodeAll(topics)
	if err != nil || len(t) == 0 {
		return Event{}, errors.Join(ErrNotOurs, err)
	}
	name, _ := t[0].(string)
	data, err := scval.Decode(value)
	if err != nil {
		return Event{}, err
	}
	m, _ := data.(map[string]any)
	e := Event{Kind: name}
	switch name {
	case "proposed":
		if len(t) != 2 {
			return Event{}, bad(name)
		}
		e.ID = num(t[1])
		e.ProposalOf, _ = m["kind"].(string)
		e.Opens, e.Ends = int64n(m["opens"]), int64n(m["ends"])
		e.RevealEnds = int64n(m["reveal_ends"])
	case "committed":
		if len(t) != 3 {
			return Event{}, bad(name)
		}
		e.ID, e.Member = num(t[1]), str(t[2])
		e.Hash, _ = m["hash"].(string)
	case "revealed":
		if len(t) != 3 {
			return Event{}, bad(name)
		}
		e.ID, e.Member = num(t[1]), str(t[2])
		e.Amounts = []int32{}
		list, _ := m["amounts"].([]any)
		for _, a := range list {
			e.Amounts = append(e.Amounts, int32(num(a)))
		}
	case "counted":
		if len(t) != 2 {
			return Event{}, bad(name)
		}
		e.ID = num(t[1])
		e.Passed, _ = m["passed"].(bool)
	case "executed":
		if len(t) != 2 {
			return Event{}, bad(name)
		}
		e.ID = num(t[1])
	default:
		return Event{}, ErrNotOurs
	}
	return e, nil
}

func decodeAll(topics []string) ([]any, error) {
	out := make([]any, 0, len(topics))
	for _, t := range topics {
		v, err := scval.Decode(t)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func bad(name string) error {
	return fmt.Errorf("the %s event has the wrong topics", name)
}

func num(v any) int {
	n, _ := v.(int64)
	return int(n)
}

func int64n(v any) int64 {
	n, _ := v.(int64)
	return n
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
