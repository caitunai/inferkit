package imageinput

import (
	"context"
	"errors"
	"io"
)

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func contextReader(ctx context.Context, reader io.Reader) io.Reader {
	return readerFunc(func(p []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, errors.Join(ErrLocalFile, err)
		}
		return reader.Read(p)
	})
}
