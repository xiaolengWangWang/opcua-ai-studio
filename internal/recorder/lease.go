package recorder

import "errors"

// Archive leases are sidecar locks kept beside each SQLite volume. The sidecar
// is intentionally never removed: deleting a lock file could split the lock
// inode and let another process bypass an active lease.
var errArchiveLeaseUnavailable = errors.New("SQLite archive lease unavailable")

func acquireSharedArchiveLease(databasePath string) (func() error, error) {
	release, ok, err := acquirePlatformArchiveLease(databasePath+".lease", false, false)
	if err != nil { return nil, err }
	if !ok { return nil, errArchiveLeaseUnavailable }
	return release, nil
}

func tryExclusiveArchiveLease(databasePath string) (func() error, bool, error) {
	return acquirePlatformArchiveLease(databasePath+".lease", true, true)
}


// acquireDatabaseInitLease serializes SQLite's first-time WAL/schema setup
// without excluding other processes from the active database after startup.
func acquireDatabaseInitLease(databasePath string) (func() error, error) {
	release, ok, err := acquirePlatformArchiveLease(databasePath+".init.lease", true, false)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errArchiveLeaseUnavailable
	}
	return release, nil
}
