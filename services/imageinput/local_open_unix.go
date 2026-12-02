//go:build unix

package imageinput

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openLocalFile(root *os.Root, name string) (*os.File, error) {
	// A FIFO must not block Open before the regular-file check can reject it.
	file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.Join(ErrLocalFile, err)
	}
	return file, nil
}
