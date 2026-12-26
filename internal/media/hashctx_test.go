package media

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestHashFileContextStops(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(p, []byte("some bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := HashFileContext(ctx, p); !errors.Is(err, context.Canceled) {
		t.Errorf("HashFileContext with a cancelled context = %v", err)
	}
	got, err := HashFileContext(t.Context(), p)
	if err != nil || got != fmt.Sprintf("%x", sha256.Sum256([]byte("some bytes"))) {
		t.Errorf("HashFileContext = %q, %v", got, err)
	}
	if _, err := HashFileContext(t.Context(), p+".nope"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("HashFileContext of a missing file = %v", err)
	}
}
