//go:build !windows

package rpc

import "os"

// replaceFile moves from over to (os.Rename): on Unix a rename replaces a
// file someone has open.
func replaceFile(from, to string) error { return os.Rename(from, to) }
