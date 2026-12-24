package main

import "syscall"

func lstatAt(fd int, name string, st *syscall.Stat_t) error {
	const atSymlinkNoFollow = 0x100
	return syscall.Fstatat(fd, name, st, atSymlinkNoFollow)
}
