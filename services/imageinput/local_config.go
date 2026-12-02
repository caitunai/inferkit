package imageinput

import (
	"errors"
	"io/fs"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

const maxLocalMappings = 16

// Mapping maps one URL directory prefix to a trusted, container-visible directory.
type Mapping struct {
	URLPrefix string `mapstructure:"urlPrefix"`
	Directory string `mapstructure:"directory"`
}

// Config contains shared image source settings for classification and OCR.
type Config struct {
	loadErr       error
	LocalMappings []Mapping
}

// Configuration reads mappings after local and published configuration are merged.
func Configuration(v *viper.Viper) *Config {
	if !v.IsSet("image.input.localMappings") {
		return nil
	}
	c := &Config{}
	c.loadErr = v.UnmarshalKey("image.input.localMappings", &c.LocalMappings)
	return c
}

// Validate rejects malformed configuration rather than silently enabling HTTP fallback.
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	if c.loadErr != nil {
		return errors.Join(ErrLocalConfig, c.loadErr)
	}
	if len(c.LocalMappings) > maxLocalMappings {
		return ErrLocalConfig
	}
	seen := make(map[string]struct{}, len(c.LocalMappings))
	for _, mapping := range c.LocalMappings {
		prefix, err := mapping.prefix()
		if err != nil {
			return err
		}
		key := prefix.Scheme + "://" + strings.ToLower(prefix.Host) + prefix.Path
		if _, duplicate := seen[key]; duplicate {
			return ErrLocalConfig
		}
		seen[key] = struct{}{}
	}
	return nil
}

func (m Mapping) prefix() (*url.URL, error) {
	u, err := parseSourceURL(m.URLPrefix)
	if err != nil {
		return nil, errors.Join(ErrLocalConfig, err)
	}
	if u.RawQuery != "" || u.ForceQuery || !strings.HasSuffix(u.Path, "/") || !filepath.IsAbs(m.Directory) {
		return nil, ErrLocalConfig
	}
	if u.Path != "/" && !validLocalName(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")) {
		return nil, ErrLocalConfig
	}
	return u, nil
}

func validLocalName(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\\x00")
}
