package imageinput

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestLocalConfigurationParsingAndValidation(t *testing.T) {
	t.Parallel()
	v := viper.New()
	if c := Configuration(v); c != nil {
		t.Fatal("local mappings should be opt in")
	}
	v.SetConfigType("toml")
	if err := v.ReadConfig(strings.NewReader(`
[[image.input.localMappings]]
urlPrefix="https://cdn.example.com/fingergraffiti/images/"
directory="/mnt/oss/fingergraffiti/images"
`)); err != nil {
		t.Fatal(err)
	}
	c := Configuration(v)
	if c == nil || len(c.LocalMappings) != 1 || c.LocalMappings[0].URLPrefix != localPrefix {
		t.Fatal("mapping configuration was not loaded")
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	v.Set("image.input.localMappings", "not-an-array")
	if err := Configuration(v).Validate(); !errors.Is(err, ErrLocalConfig) {
		t.Fatalf("malformed configuration silently disabled local reads: %v", err)
	}
}

func TestLocalConfigurationRejectsUnsafePrefixes(t *testing.T) {
	t.Parallel()
	prefixes := []string{
		"file:///etc/", "https://user:secret@cdn.example.com/images/",
		"https://cdn.example.com/images/?resize=1", "https://cdn.example.com/images/#part",
		"https://cdn.example.com/images", "https://cdn.example.com/images/../",
		"https://cdn.example.com/images/%2e%2e/", "https://cdn.example.com/images/%5C/",
	}
	for _, prefix := range prefixes {
		c := &Config{LocalMappings: []Mapping{{URLPrefix: prefix, Directory: "/mnt/oss"}}}
		if err := c.Validate(); !errors.Is(err, ErrLocalConfig) {
			t.Errorf("unsafe prefix accepted: %s %v", prefix, err)
		}
	}
	c := &Config{LocalMappings: []Mapping{{URLPrefix: localPrefix, Directory: "relative/path"}}}
	if err := c.Validate(); !errors.Is(err, ErrLocalConfig) {
		t.Fatalf("relative root accepted: %v", err)
	}
}

func TestLocalConfigurationRejectsDuplicateAndExcessiveMappings(t *testing.T) {
	t.Parallel()
	mapping := Mapping{URLPrefix: localPrefix, Directory: t.TempDir()}
	for _, count := range []int{2, maxLocalMappings + 1} {
		mappings := make([]Mapping, count)
		for i := range mappings {
			mappings[i] = mapping
		}
		if _, err := NewLocal(&Config{LocalMappings: mappings}); !errors.Is(err, ErrLocalConfig) {
			t.Fatalf("invalid mapping count %d accepted: %v", count, err)
		}
	}
	if _, err := NewLocal(&Config{LocalMappings: []Mapping{{URLPrefix: localPrefix, Directory: "/nonexistent-inferkit-local-root"}}}); !errors.Is(err, ErrLocalConfig) {
		t.Fatalf("missing directory did not fail startup: %v", err)
	}
}
