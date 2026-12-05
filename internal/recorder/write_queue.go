package recorder

import (
	"errors"
	"time"
)

var errCommitOutcomeUnknown = errors.New("SQLite commit outcome unknown")

const maxWriteAttempts = 3

// retryWrite retries only errors known to have rolled back before COMMIT.
// A failed COMMIT is never replayed: the transaction may already be durable.
func retryWrite(write func() error, isBusy func(error) bool, wait func(time.Duration)) error {
	for attempt := 0; ; attempt++ {
		err := write()
		if err == nil {
			return nil
		}
		if errors.Is(err, errCommitOutcomeUnknown) || !isBusy(err) || attempt+1 >= maxWriteAttempts {
			return err
		}
		wait(25 * time.Millisecond * time.Duration(1<<attempt))
	}
}
