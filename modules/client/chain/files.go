package chain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// Files keeps texts in a folder, each under its own fingerprint (the
// SHA-256 of its bytes, in hex). It implements votes.TextStore. Anyone can
// check a stored text against its name.
type Files struct{ Dir string }

var fingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)

// MaxText is the largest text kept, in bytes.
const MaxText = 1 << 20

// Get reads a text; the second value is false when there is none.
func (f Files) Get(_ context.Context, fp string) ([]byte, bool, error) {
	if !fingerprint.MatchString(fp) {
		return nil, false, nil
	}
	b, err := os.ReadFile(filepath.Join(f.Dir, fp))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// Put keeps the bytes and returns their fingerprint.
func (f Files) Put(_ context.Context, b []byte) (string, error) {
	if len(b) > MaxText {
		return "", errors.New("the text is too long")
	}
	sum := sha256.Sum256(b)
	fp := hex.EncodeToString(sum[:])
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(f.Dir, fp)
	if _, err := os.Stat(path); err == nil {
		return fp, nil
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", err
	}
	return fp, os.Rename(tmp, path)
}
