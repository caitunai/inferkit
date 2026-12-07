package imageinput

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/caitun/inferkit/services/imagetiming"
)

func TestSourceBackendReportsSelectedReadPath(t *testing.T) {
	t.Parallel()
	_, store := localFixture(t)
	client, calls := trackingHTTP(t)
	mapped := localPrefix + localName
	tests := []struct {
		err     error
		source  Source
		backend string
	}{
		{nil, Source{URL: mapped}, "local"},
		{ErrLocalFile, Source{URL: localPrefix + "missing.jpeg"}, "local"},
		{nil, Source{URL: mapped + "?signature=private"}, "http"},
		{nil, Source{URL: mapped, Reader: strings.NewReader("upload")}, "reader"},
		{ErrURL, Source{URL: "invalid"}, ""},
	}
	for _, test := range tests {
		var logs bytes.Buffer
		logger := zerolog.New(&logs)
		ctx, trace := imagetiming.NewOCR(logger.WithContext(t.Context()))
		_, err := store.Read(ctx, client, test.source, 1024)
		if !errors.Is(err, test.err) {
			t.Fatalf("read error = %v, want %v", err, test.err)
		}
		trace.Finish(ctx, err == nil, 0)
		assertSourceBackendLog(t, &logs, test.backend)
	}
	if calls.Load() != 1 {
		t.Fatalf("HTTP calls = %d, want only the query-bearing URL", calls.Load())
	}
}

func assertSourceBackendLog(t *testing.T, logs *bytes.Buffer, want string) {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(logs.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	if fields["source_backend"] != want {
		t.Errorf("source_backend = %v, want %q", fields["source_backend"], want)
	}
	if strings.Contains(logs.String(), localPrefix) || strings.Contains(logs.String(), "signature=") {
		t.Fatal("timing log leaked image URL")
	}
}
