// Package document is the type of a charter, a proposal's text and an item:
// one JSON object with sections, each public, for members or for one role.
//
// Two files make a document, both in Store and both named by the SHA-256 of
// their bytes:
//   - the skeleton: kind, version and, for each section, id, visibility,
//     title and the hash of its content. Its hash is the document's
//     fingerprint, the one the ledger holds. So a reader who may not read a
//     section still checks the whole document: the section hashes are in
//     the skeleton.
//   - one file per section, named by its hash: the content.
//
// A fingerprint that names a plain file (no skeleton) is read as a document
// of one public section, so what was kept before documents still reads.
//
// What this does not do: Store serves any file to whoever knows its name,
// and the names are on the ledger. A restricted section is kept from callers
// of the API, not from a reader of Store, until it is sealed. See
// docs/clan-api.md.
package document

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"
)

// The kinds of who may read a section.
const (
	Public  = "public"
	Members = "members"
	// RolePrefix starts "role:partner", "role:agent", "role:operator".
	RolePrefix = "role:"
)

// Kind is the value of a document's `kind`.
const Kind = "document"

// Section is one part of a document as a caller receives it.
type Section struct {
	ID         string `json:"id"`
	Visibility string `json:"visibility"`
	Title      string `json:"title"`
	// Hash is the SHA-256 of the content, in hex. It is always shown.
	Hash string `json:"hash"`
	// Access is granted or denied: whether this caller may read it.
	Access string `json:"access"`
	// State is ok, missing (no copy has the content) or mismatch (what a
	// copy has does not hash to Hash, so it is not served). Only for a
	// granted section.
	State string `json:"state,omitempty"`
	// Type and Encoding say how to read Content: utf8 text as it is, any
	// other type in base64.
	Type     string  `json:"type,omitempty"`
	Encoding string  `json:"encoding,omitempty"`
	Content  *string `json:"content"`
}

// Document is what the API returns.
type Document struct {
	Kind        string    `json:"kind"`
	State       string    `json:"state"` // ok, missing or mismatch
	Version     int       `json:"version"`
	Fingerprint string    `json:"fingerprint"`
	Sections    []Section `json:"sections"`
}

// Skeleton is the file the fingerprint names.
type Skeleton struct {
	Kind     string            `json:"kind"`
	Version  int               `json:"version"`
	Sections []SkeletonSection `json:"sections"`
}

// SkeletonSection is a section without its content.
type SkeletonSection struct {
	ID         string `json:"id"`
	Visibility string `json:"visibility"`
	Title      string `json:"title"`
	Hash       string `json:"hash"`
}

// Source is a section as its author writes it.
type Source struct {
	ID         string
	Visibility string
	Title      string
	Content    []byte
}

// Text is Store, as far as a reader needs it.
type Text interface {
	Get(ctx context.Context, fingerprint string) ([]byte, bool, error)
}

// Caller is who asks. The zero value is a stranger.
type Caller struct {
	Account string
	Member  bool
	// Standing is the role a decision of the clan gave the member (not a
	// role they only declared), or empty.
	Standing string
}

// May says whether the caller may read a section of that visibility.
func (c Caller) May(visibility string) bool {
	switch {
	case visibility == Public:
		return true
	case visibility == Members:
		return c.Member
	case strings.HasPrefix(visibility, RolePrefix):
		return c.Member && c.Standing != "" &&
			c.Standing == strings.TrimPrefix(visibility, RolePrefix)
	}
	return false
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Build makes the skeleton, the files of the sections (by hash) and the
// fingerprint, for an author to put in Store. The skeleton is canonical:
// the same document always has the same fingerprint.
func Build(
	version int, sections []Source,
) (fingerprint string, files map[string][]byte, err error) {
	sk := Skeleton{Kind: Kind, Version: version}
	files = map[string][]byte{}
	for _, s := range sections {
		sk.Sections = append(sk.Sections, SkeletonSection{
			s.ID, s.Visibility, s.Title, sum(s.Content)})
		files[sum(s.Content)] = s.Content
	}
	b, err := json.Marshal(sk)
	if err != nil {
		return "", nil, err
	}
	files[sum(b)] = b
	return sum(b), files, nil
}

// Load reads the document a fingerprint names and shows the caller the
// sections they may read. A section is fetched only when they may. The
// document's State is missing when the skeleton is not in Store and
// mismatch when it does not hash to the fingerprint.
func Load(
	ctx context.Context, t Text, fingerprint string, who Caller,
) (Document, error) {
	d := Document{Kind: Kind, State: "missing", Fingerprint: fingerprint,
		Sections: []Section{}}
	b, ok, err := t.Get(ctx, fingerprint)
	switch {
	case err != nil:
		return d, err
	case !ok:
		return d, nil
	case sum(b) != fingerprint:
		d.State = "mismatch"
		return d, nil
	}
	var sk Skeleton
	if json.Unmarshal(b, &sk) != nil || sk.Kind != Kind {
		return plain(d, b), nil
	}
	d.State, d.Version = "ok", sk.Version
	for _, s := range sk.Sections {
		out := Section{ID: s.ID, Visibility: s.Visibility, Title: s.Title,
			Hash: s.Hash, Access: "denied"}
		if who.May(s.Visibility) {
			out.Access = "granted"
			if err := fill(ctx, t, &out); err != nil {
				return d, err
			}
		}
		d.Sections = append(d.Sections, out)
	}
	return d, nil
}

// plain reads a file that is not a skeleton as one public section.
func plain(d Document, b []byte) Document {
	d.State, d.Version = "ok", 1
	s := Section{ID: "text", Visibility: Public, Title: title(b),
		Hash: sum(b), Access: "granted", State: "ok"}
	wrap(&s, b)
	d.Sections = []Section{s}
	return d
}

func fill(ctx context.Context, t Text, s *Section) error {
	b, ok, err := t.Get(ctx, s.Hash)
	switch {
	case err != nil:
		return err
	case !ok:
		s.State = "missing"
	case sum(b) != s.Hash:
		s.State = "mismatch"
	default:
		s.State = "ok"
		wrap(s, b)
	}
	return nil
}

func wrap(s *Section, b []byte) {
	s.Type = http.DetectContentType(b)
	if utf8.Valid(b) && strings.HasPrefix(s.Type, "text/") {
		s.Encoding = "utf8"
		c := string(b)
		s.Content = &c
		return
	}
	s.Encoding = "base64"
	c := base64.StdEncoding.EncodeToString(b)
	s.Content = &c
}

// Title is the title of a document: its first section's, or for a plain
// file its first line.
func (d Document) Title() string {
	if len(d.Sections) > 0 {
		return d.Sections[0].Title
	}
	return ""
}

// title is the first line of a plain text, trimmed, without a leading
// markdown mark, cut to 80 characters; empty for anything but text.
func title(b []byte) string {
	if !utf8.Valid(b) {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "# \t"))
		if line != "" {
			if r := []rune(line); len(r) > 80 {
				return string(r[:80])
			}
			return line
		}
	}
	return ""
}
