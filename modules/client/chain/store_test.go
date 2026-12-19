package chain

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	client "github.com/interlinked-project/storage/modules/client/storage"
	handler "github.com/interlinked-project/storage/modules/handler/storage"
	storage "github.com/interlinked-project/storage/modules/service/storage"
)

// writers is a Directory that lets the keys named write.
type writers []string

func (w writers) View(context.Context) (storage.View, error) {
	return storage.View{Writers: w}, nil
}

func key(t *testing.T, b byte) storage.Key {
	t.Helper()
	k, err := storage.NewKey(bytes.Repeat([]byte{b}, storage.SeedSize))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestTextsLiveInStoreAndAreCheckedOnTheWayOut(t *testing.T) {
	ctx := context.Background()
	operator := key(t, 1)
	srv := httptest.NewServer(
		handler.Handler(t.TempDir(), writers{operator.Signer()}))
	defer srv.Close()
	s := Store{client.Replicas{URLs: []string{srv.URL}, Who: operator}}

	// whoever Store lets write puts the text in, by its own client
	fp, err := s.Copies.PutBlob(ctx, []byte("The charter."))
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get(ctx, fp)
	if err != nil || !ok || string(got) != "The charter." {
		t.Fatalf("got %q %v %v", got, ok, err)
	}
	// anyone may read from a copy, with no key at all
	resp, err := http.Get(srv.URL + "/blobs/" + fp)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("a copy does not serve it plainly: %v %v", resp, err)
	}
	_ = resp.Body.Close()

	// nothing stored: no error, only "not here"
	_, ok, err = s.Get(ctx, fingerprintOf("nothing"))
	if ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if _, ok, err = s.Get(ctx, "not a fingerprint"); ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

// Store does not let a key it does not list write. This is what stops a
// member from putting a text in today: a member signs with a passkey, which
// is not such a key.
func TestOnlyAWriterStoreListsCanPutATextIn(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(
		handler.Handler(t.TempDir(), writers{key(t, 1).Signer()}))
	defer srv.Close()
	stranger := client.Replicas{URLs: []string{srv.URL}, Who: key(t, 2)}
	if _, err := stranger.PutBlob(ctx, []byte("noise")); err == nil {
		t.Fatal("a key the directory does not list put a text in")
	}
}

func fingerprintOf(s string) string { return storage.HashHex([]byte(s)) }
