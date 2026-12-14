package rpc

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// replaceWait is how long replaceFile keeps retrying a rename that another
// open handle refuses.
var replaceWait = 2 * time.Second

// replaceFile moves from over to (os.Rename). Windows refuses to replace a
// file while any handle to it lacks FILE_SHARE_DELETE, which is every
// os.ReadFile: an interface dialing the backend reads ui-token every 50 ms
// while it starts (connectBackend), and a virus scanner opens new files
// too. Such a handle closes within moments, so the rename is retried
// for up to replaceWait instead of failing the backend's start.
func replaceFile(from, to string) error {
	deadline := time.Now().Add(replaceWait)
	for delay := 10 * time.Millisecond; ; delay = min(2*delay, 200*time.Millisecond) {
		err := os.Rename(from, to)
		if err == nil || !transientRename(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
	}
}

func transientRename(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
