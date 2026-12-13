//go:build windows

package pvf

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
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
	low := uint32(size)
	high := uint32(uint64(size) >> 32)
	hMap, err := syscall.CreateFileMapping(syscall.Handle(f.Fd()), nil, syscall.PAGE_READONLY, high, low, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("CreateFileMapping %q: %w", path, err)
	}
	addr, err := syscall.MapViewOfFile(hMap, syscall.FILE_MAP_READ, 0, 0, uintptr(size))
	_ = syscall.CloseHandle(hMap)
	if err != nil {
		return nil, nil, fmt.Errorf("MapViewOfFile %q: %w", path, err)
	}
	data := unsafe.Slice((*byte)(unsafe.Pointer(addr)), int(size))
	return data, func() error {
		return syscall.UnmapViewOfFile(addr)
	}, nil
}
