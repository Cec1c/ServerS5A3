//go:build unix

package pvf

import (
	"fmt"
	"os"
	"syscall"
)

func mmapReadOnly(path string) ([]byte, func() error, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("pvf image %q is not a regular file", path)
	}
	size := info.Size()
	if size <= 0 {
		return nil, nil, fmt.Errorf("pvf image %q is empty", path)
	}
	if int64(int(size)) != size {
		return nil, nil, fmt.Errorf("pvf image %q size %d overflows int", path, size)
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, nil, fmt.Errorf("mmap %q: %w", path, err)
	}
	return data, func() error {
		return syscall.Munmap(data)
	}, nil
}
