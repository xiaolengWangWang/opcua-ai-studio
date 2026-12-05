//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package recorder

import "errors"

func acquirePlatformArchiveLease(string, bool, bool) (func() error, bool, error) {
	return nil, false, errors.New("SQLite archive leases are not supported on this operating system")
}
