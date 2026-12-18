package chain

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestTextsAreKeptUnderTheirFingerprint(t *testing.T) {
	ctx := context.Background()
	f := Files{Dir: filepath.Join(t.TempDir(), "texts")}
	fp, err := f.Put(ctx, []byte("hello"))
	if err != nil || len(fp) != 64 {
		t.Fatal(fp, err)
	}
	again, _ := f.Put(ctx, []byte("hello"))
	b, ok, err := f.Get(ctx, fp)
	if again != fp || !ok || err != nil || string(b) != "hello" {
		t.Fatal(again, ok, err, string(b))
	}
	for _, bad := range []string{"", "../x", fp[:63], fp + "0"} {
		if _, ok, err := f.Get(ctx, bad); ok || err != nil {
			t.Errorf("%q: %v %v", bad, ok, err)
		}
	}
	never := strings.Repeat("0", 64)
	if _, ok, _ := f.Get(ctx, never); ok {
		t.Error("found a text that was never kept")
	}
	if _, err := f.Put(ctx, make([]byte, MaxText+1)); err == nil {
		t.Error("a text over the limit was kept")
	}
	if left, _ := filepath.Glob(filepath.Join(f.Dir, "*.new")); len(left) > 0 {
		t.Error("a half-written file was left", left)
	}
}
