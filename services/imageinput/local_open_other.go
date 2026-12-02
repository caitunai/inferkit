//go:build !unix

package imageinput

import (
	"errors"
	"os"
)

func openLocalFile(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, errors.Join(ErrLocalFile, err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrLocalFile
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, errors.Join(ErrLocalFile, err)
	}
	return file, nil
}
