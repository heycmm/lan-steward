package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// Published Linux directories are intentionally search-only for the console
// UID (0711). OpenRoot requires directory read permission; an O_PATH handle
// needs no enumeration rights. Resolve only one validated leaf relative to
// this handle without following a symlink or blocking on a substituted FIFO.
func openStableLeaf(dir, name string) (*os.File, error) {
	root, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	fd, err := unix.Openat(root, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
