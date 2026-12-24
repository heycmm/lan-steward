//go:build !linux

package main

import "os"

func openStableLeaf(dir, name string) (*os.File, error) {
	return os.OpenInRoot(dir, name)
}
