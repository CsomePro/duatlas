package main

import (
	"syscall"
	"unsafe"
)

// Go's syscall package does not export Fstatat on linux/amd64.
func lstatAt(fd int, name string, st *syscall.Stat_t) error {
	const atSymlinkNoFollow = 0x100
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_NEWFSTATAT, uintptr(fd),
		uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(st)), atSymlinkNoFollow, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
