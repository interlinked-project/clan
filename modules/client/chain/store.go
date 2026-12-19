package chain

import (
	"context"
	"regexp"

	client "github.com/interlinked-project/storage/modules/client/storage"
)

var fingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Store reads a clan's texts from Store, the storage block the courses use,
// and not from a place of the clan's own. It implements votes.Text. A text
// is a blob named by its fingerprint, so any copy serves it and anyone can
// check it. The ledger holds only the fingerprint.
//
// The operator only reads. Writing a text is Store's own signed write by a
// key its Directory lists (see docs/clan-api.md for what a member's write
// needs that Store does not have yet). Reading needs no key.
type Store struct{ Copies client.Replicas }

// Get reads a text from the first copy that has it. The second value is
// false when no copy has it.
func (s Store) Get(ctx context.Context, fp string) ([]byte, bool, error) {
	if !fingerprint.MatchString(fp) {
		return nil, false, nil
	}
	b, err := s.Copies.Blob(ctx, fp)
	switch {
	case err == nil:
		return b, true, nil
	case err.Error() == notFound:
		// Store does not export its "not found", only its words
		return nil, false, nil
	}
	return nil, false, err
}

// notFound is what Store says when no copy has the blob.
const notFound = "not found"
