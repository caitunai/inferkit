package imageinput

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-resty/resty/v2"

	"github.com/caitun/inferkit/xutil"
)

const (
	localPrefix = "https://cdn.example.com/fingergraffiti/images/"
	localName   = "sample.jpeg"
	localBody   = "local image bytes"
)

type localRoundTripFunc func(*http.Request) (*http.Response, error)

func (f localRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func localFixture(t *testing.T) (string, *LocalStore) {
	t.Helper()
	directory := t.TempDir()
	writeLocalFixture(t, directory, localName, localBody)
	return directory, testLocalStore(t, []Mapping{{URLPrefix: localPrefix, Directory: directory}})
}

func writeLocalFixture(t *testing.T, directory, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func testLocalStore(t *testing.T, mappings []Mapping) *LocalStore {
	t.Helper()
	store, err := NewLocal(&Config{LocalMappings: mappings})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return store
}

func trackingHTTP(t *testing.T) (*resty.Client, *atomic.Int64) {
	t.Helper()
	calls := new(atomic.Int64)
	client := resty.New().SetTransport(localRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("remote")),
			Header: make(http.Header), Request: r,
		}, nil
	}))
	t.Cleanup(client.GetClient().CloseIdleConnections)
	return client, calls
}

func TestLocalReadNeverFallsBackToHTTP(t *testing.T) {
	t.Parallel()
	directory, store := localFixture(t)
	writeLocalFixture(t, directory, "empty.jpeg", "")
	client, calls := trackingHTTP(t)
	tests := []struct {
		err   error
		name  string
		limit int64
	}{
		{nil, localName, 1024},
		{ErrLocalFile, "missing.jpeg", 1024},
		{ErrLocalFile, "empty.jpeg", 1024},
		{ErrTooLarge, localName, 3},
		{ErrURL, "../outside.jpeg", 1024},
		{ErrURL, "%2e%2e/outside.jpeg", 1024},
		{ErrURL, "%2Fetc/passwd", 1024},
		{ErrURL, "nested/%2e%2e/secret", 1024},
		{ErrURL, "nested%5Csecret", 1024},
		{ErrURL, "", 1024},
	}
	for _, test := range tests {
		data, err := store.Read(t.Context(), client, Source{URL: localPrefix + test.name}, test.limit)
		if !errors.Is(err, test.err) {
			t.Errorf("%s: %v, want %v", test.name, err, test.err)
		}
		if test.err == nil && string(data) != localBody {
			t.Errorf("unexpected local content: %q", data)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("mapped requests must never make an HTTP request")
	}
}

func TestLocalReadPreservesUnmappedURLsAndUploadPrecedence(t *testing.T) {
	t.Parallel()
	_, store := localFixture(t)
	client, calls := trackingHTTP(t)
	urls := []string{
		"https://cdn.example.com.evil.test/fingergraffiti/images/sample.jpeg",
		"https://cdn.example.com/fingergraffiti/images-other/sample.jpeg",
		"http://cdn.example.com/fingergraffiti/images/sample.jpeg",
		localPrefix + localName + "?x-oss-process=image/resize,w_100",
	}
	for _, raw := range urls {
		data, err := store.Read(t.Context(), client, Source{URL: raw}, 1024)
		if err != nil || string(data) != "remote" {
			t.Errorf("unmapped URL: %q %v", data, err)
		}
	}
	if calls.Load() != int64(len(urls)) {
		t.Fatal("unmapped URL behavior changed")
	}
	data, err := store.Read(t.Context(), client, Source{URL: localPrefix + "missing.jpeg", Reader: bytes.NewBufferString("upload")}, 1024)
	if err != nil || string(data) != "upload" || calls.Load() != int64(len(urls)) {
		t.Fatalf("uploaded bytes must take precedence: %q %v", data, err)
	}
}

func TestLocalReadConfinesSymlinksAndRejectsDirectories(t *testing.T) {
	t.Parallel()
	directory, store := localFixture(t)
	outside := filepath.Join(t.TempDir(), "private.jpeg")
	if err := os.WriteFile(outside, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(directory, "escape.jpeg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(directory, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	client, calls := trackingHTTP(t)
	for _, name := range []string{"escape.jpeg", "folder"} {
		if _, err := store.Read(t.Context(), client, Source{URL: localPrefix + name}, 1024); !errors.Is(err, ErrLocalFile) {
			t.Fatalf("unsafe local file %s was accepted: %v", name, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unsafe local reads must not fall back to HTTP")
	}
}

func TestLocalReadPermissionCancellationAndClose(t *testing.T) {
	t.Parallel()
	directory, store := localFixture(t)
	client, calls := trackingHTTP(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.Read(ctx, client, Source{URL: localPrefix + localName}, 1024); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancellation lost: %v", err)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(filepath.Join(directory, localName), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Read(t.Context(), client, Source{URL: localPrefix + localName}, 1024); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("permission failure lost: %v", err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(t.Context(), client, Source{URL: localPrefix + localName}, 1024); !errors.Is(err, ErrLocalFile) {
		t.Fatalf("closed root accepted: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("canceled or failed reads must never use HTTP")
	}
}

func TestLocalMappingUsesLongestPrefixWithoutBroaderFallback(t *testing.T) {
	t.Parallel()
	broad := t.TempDir()
	if err := os.Mkdir(filepath.Join(broad, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeLocalFixture(t, filepath.Join(broad, "nested"), localName, localBody)
	store := testLocalStore(t, []Mapping{
		{URLPrefix: localPrefix, Directory: broad},
		{URLPrefix: localPrefix + "nested/", Directory: t.TempDir()},
	})
	client, calls := trackingHTTP(t)
	if _, err := store.Read(t.Context(), client, Source{URL: localPrefix + "nested/" + localName}, 1024); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file under longest prefix must fail: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("missing file under longest prefix fell back to HTTP")
	}
}

func TestConcurrentLocalReads(t *testing.T) {
	t.Parallel()
	_, store := localFixture(t)
	client, calls := trackingHTTP(t)
	group := xutil.ErrGroup(t.Context(), "local_image_read_test").Limit(8)
	for range 32 {
		group.Go(func(ctx context.Context) error {
			data, err := store.Read(ctx, client, Source{URL: localPrefix + localName}, 1024)
			if err != nil {
				return err
			}
			if string(data) != localBody {
				return ErrInput
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("concurrent local reads made HTTP requests")
	}
}
