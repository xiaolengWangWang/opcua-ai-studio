package recorder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
)

// ReadProfile selects the bounded read-pool sizing used by the application.
type ReadProfile uint8

const (
	// ProfileDesktop is sized for the local GUI application.
	ProfileDesktop ReadProfile = iota
	// ProfileWebServer is sized for concurrent Web API readers.
	ProfileWebServer
)

func (p ReadProfile) limits() (maxOpen, maxIdle int, idleTimeout time.Duration) {
	cpus := runtime.NumCPU()
	if cpus < 1 {
		cpus = 1
	}
	if p == ProfileWebServer {
		maxOpen = min(8, cpus)
		maxIdle = min(4, maxOpen)
		idleTimeout = 3 * time.Minute
		return
	}
	maxOpen = min(4, cpus)
	maxIdle = min(2, maxOpen)
	idleTimeout = 5 * time.Minute
	return
}

type unifiedReadPool struct {
	db      *sql.DB
	release func() error
}

func openUnifiedReadOnly(path string, profile ReadProfile) (*unifiedReadPool, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	release, err := acquireSharedArchiveLease(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open(driverName, readOnlyDSN(path))
	if err != nil {
		return nil, errors.Join(err, release())
	}
	maxOpen, maxIdle, idleTimeout := profile.limits()
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxIdle)
	db.SetConnMaxIdleTime(idleTimeout)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("ping SQLite read pool: %w", err), db.Close(), release())
	}
	var queryOnly int
	if err := db.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		return nil, errors.Join(fmt.Errorf("verify SQLite query_only: %w", err), db.Close(), release())
	}
	if queryOnly != 1 {
		return nil, errors.Join(errors.New("SQLite read pool is not query_only"), db.Close(), release())
	}
	return &unifiedReadPool{db: db, release: release}, nil
}

func (p *unifiedReadPool) Close() error {
	if p == nil {
		return nil
	}
	var err error
	if p.db != nil {
		err = p.db.Close()
		p.db = nil
	}
	if p.release != nil {
		err = errors.Join(err, p.release())
		p.release = nil
	}
	return err
}
