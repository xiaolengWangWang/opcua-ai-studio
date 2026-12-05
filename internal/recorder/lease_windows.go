//go:build windows

package recorder

import (
	"errors"
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

func acquirePlatformArchiveLease(path string, exclusive, nonblocking bool) (func() error, bool, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil { return nil, false, err }
	var flags uint32
	if exclusive { flags |= windows.LOCKFILE_EXCLUSIVE_LOCK }
	if nonblocking { flags |= windows.LOCKFILE_FAIL_IMMEDIATELY }
	var overlapped windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &overlapped); err != nil {
		_ = file.Close()
		if nonblocking && errors.Is(err, windows.ERROR_LOCK_VIOLATION) { return nil, false, nil }
		return nil, false, err
	}
	var once sync.Once
	var releaseErr error
	return func() error {
		once.Do(func() {
			var overlapped windows.Overlapped
			unlockErr := windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &overlapped)
			releaseErr = errors.Join(unlockErr, file.Close())
		})
		return releaseErr
	}, true, nil
}
