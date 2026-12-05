//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package recorder

import (
	"errors"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

func acquirePlatformArchiveLease(path string, exclusive, nonblocking bool) (func() error, bool, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil { return nil, false, err }
	operation := unix.LOCK_SH
	if exclusive { operation = unix.LOCK_EX }
	if nonblocking { operation |= unix.LOCK_NB }
	if err := unix.Flock(int(file.Fd()), operation); err != nil {
		_ = file.Close()
		if nonblocking && (errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN)) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var once sync.Once
	var releaseErr error
	return func() error {
		once.Do(func() {
			unlockErr := unix.Flock(int(file.Fd()), unix.LOCK_UN)
			releaseErr = errors.Join(unlockErr, file.Close())
		})
		return releaseErr
	}, true, nil
}
