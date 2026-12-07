package imageinput

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/go-resty/resty/v2"

	"github.com/caitun/inferkit/services/imagetiming"
)

// LocalStore holds immutable mappings and directory handles until its owner stops ingress.
type LocalStore struct {
	closeErr error
	mappings []localMapping
	once     sync.Once
}

type localMapping struct {
	prefix *url.URL
	root   *os.Root
}

// NewLocal opens every configured root at startup, closing partial results on failure.
func NewLocal(c *Config) (*LocalStore, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	store := &LocalStore{}
	if c == nil {
		return store, nil
	}
	for _, mapping := range c.LocalMappings {
		opened, err := openMapping(mapping)
		if err != nil {
			return nil, errors.Join(err, store.Close())
		}
		store.mappings = append(store.mappings, opened)
	}
	slices.SortFunc(store.mappings, func(a, b localMapping) int { return cmp.Compare(len(b.prefix.Path), len(a.prefix.Path)) })
	return store, nil
}

func openMapping(mapping Mapping) (localMapping, error) {
	prefix, err := mapping.prefix()
	if err != nil {
		return localMapping{}, err
	}
	root, err := os.OpenRoot(mapping.Directory)
	if err != nil {
		return localMapping{}, errors.Join(ErrLocalConfig, err)
	}
	return localMapping{prefix: prefix, root: root}, nil
}

// Close releases roots after admitted image reads have stopped. Nil and repeated calls are safe.
func (s *LocalStore) Close() error {
	if s == nil {
		return nil
	}
	s.once.Do(func() {
		for _, mapping := range s.mappings {
			if err := mapping.root.Close(); err != nil {
				s.closeErr = errors.Join(s.closeErr, ErrLocalFile, err)
			}
		}
	})
	return s.closeErr
}

// Read retains upload precedence and original URL identity. A mapped read never
// falls back to HTTP. Query-bearing URLs keep their remote image processing semantics.
func (s *LocalStore) Read(ctx context.Context, client *resty.Client, src Source, maxBytes int64) ([]byte, error) {
	if s == nil || len(s.mappings) == 0 || src.Reader != nil || src.URL == "" {
		return Read(ctx, client, src, maxBytes)
	}
	u, err := parseSourceURL(src.URL)
	if err != nil {
		return nil, err
	}
	mapping := s.match(u)
	if mapping == nil {
		return Read(ctx, client, src, maxBytes)
	}
	imagetiming.RecordSourceBackend(ctx, imagetiming.SourceLocal)
	name := strings.TrimPrefix(u.Path, mapping.prefix.Path)
	if !validLocalName(name) {
		return nil, ErrURL
	}
	return mapping.read(ctx, name, maxBytes)
}

func (s *LocalStore) match(u *url.URL) *localMapping {
	if u.RawQuery != "" || u.ForceQuery {
		return nil
	}
	for i := range s.mappings {
		mapping := &s.mappings[i]
		if u.Scheme == mapping.prefix.Scheme && strings.EqualFold(u.Host, mapping.prefix.Host) && strings.HasPrefix(u.Path, mapping.prefix.Path) {
			return mapping
		}
	}
	return nil
}

func (m *localMapping) read(ctx context.Context, name string, maxBytes int64) (data []byte, returnErr error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(ErrLocalFile, err)
	}
	file, err := openLocalFile(m.root, name)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, ErrLocalFile, closeErr)
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(ErrLocalFile, err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrLocalFile
	}
	if info.Size() > maxBytes {
		return nil, ErrTooLarge
	}
	data, err = ReadLimited(contextReader(ctx, file), maxBytes, ErrLocalFile)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, errors.Join(ErrLocalFile, err)
	}
	return data, nil
}
