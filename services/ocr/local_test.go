package ocr

import (
	"errors"
	"os"
	"testing"

	"github.com/spf13/viper"

	"github.com/caitun/inferkit/services/imageinput"
	"github.com/caitun/inferkit/services/imagetiming"
)

func TestConfiguredLocalOCRSource(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	data, err := os.ReadFile("../imagefilter/testdata/sample.png")
	if err != nil {
		t.Fatal(err)
	}
	writeLocalOCRFixture(t, directory, data)
	v := viper.New()
	v.Set("image.input.localMappings", []map[string]string{{"urlPrefix": "https://cdn.example.com/images/", "directory": directory}})
	c := Configuration(v)
	local, err := imageinput.NewLocal(c.Input)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := local.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	service := &Service{config: c, local: local}
	ctx, _ := imagetiming.NewOCR(t.Context())
	img, err := service.readImage(ctx, imageinput.Source{URL: "https://cdn.example.com/images/image.png"})
	if err != nil || img.Bounds().Empty() {
		t.Fatalf("configured OCR local source: %v", err)
	}
	if _, err = service.readImage(ctx, imageinput.Source{URL: "https://cdn.example.com/images/missing.png"}); !errors.Is(err, ErrSource) || !errors.Is(err, imageinput.ErrLocalFile) {
		t.Fatalf("local OCR source failure classification: %v", err)
	}
}

func writeLocalOCRFixture(t *testing.T, directory string, data []byte) {
	t.Helper()
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := root.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if err = root.WriteFile("image.png", data, 0o600); err != nil {
		t.Fatal(err)
	}
}
