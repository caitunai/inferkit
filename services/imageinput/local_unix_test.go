//go:build unix

package imageinput

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLocalReadRejectsFIFOWithoutOpeningABlockingReader(t *testing.T) {
	t.Parallel()
	directory, store := localFixture(t)
	if err := unix.Mkfifo(filepath.Join(directory, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(t.Context(), nil, Source{URL: localPrefix + "pipe"}, 1024); !errors.Is(err, ErrLocalFile) {
		t.Fatalf("FIFO accepted: %v", err)
	}
	if err := os.Symlink(localName, filepath.Join(directory, "inside.jpeg")); err != nil {
		t.Fatal(err)
	}
	data, err := store.Read(t.Context(), nil, Source{URL: localPrefix + "inside.jpeg"}, 1024)
	if err != nil || string(data) != localBody {
		t.Fatalf("confined relative symlink failed: %q %v", data, err)
	}
}
