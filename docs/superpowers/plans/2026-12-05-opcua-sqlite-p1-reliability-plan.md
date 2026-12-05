# OPC UA AI Studio SQLite P1 Reliability Implementation Plan

> **For agentic workers:** Execute task-by-task using test-first changes. Keep all work on `fix/sqlite-p1-reliability-v1.1.1`; do not write to `main` directly.

**Goal:** Resolve the three P1 findings from the SQLite v1.6 implementation audit without changing existing user database formats or GUI behavior.

**Architecture:** Keep the existing SQLite schema and asynchronous recorder API. Retain failed accepted batches and stop accepting new writes after a permanent storage failure; add cross-process shared/exclusive sidecar leases around application-managed database readers, writers, rotation and pruning; use the modernc pure-Go SQLite driver in both CGO and non-CGO builds.

**Tech Stack:** Go 1.26, database/sql, modernc.org/sqlite v1.60.1, golang.org/x/sys, GitHub Actions.

**Spec:** `docs/validation/sqlite-v1.6-implementation-audit.md`; design constraints in `docs/database/sqlite-unified-design-v1.6.md`.

## Global Constraints

- Preserve existing SQLite tables and user data; do not perform an automatic schema rewrite or migration.
- Preserve the current asynchronous, non-blocking Record API and existing queue-overflow counter semantics.
- A failed accepted batch must remain available in memory until the recorder is closed; never silently clear it.
- Do not replay a transaction when commit outcome is uncertain.
- Keep a volume lease for every application-managed active or read-only database use; prune only after a non-blocking exclusive lease succeeds.
- Keep CGO enabled where required by the Fyne Windows desktop build; unify only the SQLite driver.
- Do not merge to `main` until Windows, Linux, race, and pure-Go CI jobs pass.

## Review Focus

- SQLite returns BUSY/LOCKED before commit: bounded retries must occur and must stop after the configured attempt limit.
- SQLite commit returns an error: do not automatically replay the batch because the commit result may be uncertain.
- Queue already contains accepted records when a permanent write failure occurs: preserve them and reject later enqueues.
- A second process reads an older volume while pruning runs: retain the database, WAL and SHM until its lease is released.
- CGO-enabled Windows/Linux and CGO-disabled Linux builds: both must register the same SQLite driver name and pass recorder tests.

---

### Task 1: Preserve failed recorder batches

**Files:**
- Modify: `internal/recorder/recorder.go`
- Modify: `internal/recorder/history.go`
- Modify: `internal/recorder/driver_cgo.go`
- Modify: `internal/recorder/driver_purego.go`
- Test: `internal/recorder/health_test.go`
- Create: `internal/recorder/write_queue_test.go`

**Interfaces:**
- Preserve `Health() (int64, error)`.
- Add a read-only `PendingStats() (uncommitted, outcomeUnknown int64)` accessor.
- Add bounded retry helper with retry predicate and injected wait function for deterministic tests.
- Mark commit errors with an `errCommitOutcomeUnknown` sentinel; driver-specific `isBusy(error) bool` recognizes only SQLite BUSY/LOCKED.

- [ ] Add failing tests `TestRecorderRetainsFailedBatchAndRejectsNewWrites`, `TestRetryWriteRetriesKnownBusyErrors`, and `TestRetryWriteDoesNotReplayUnknownCommit`.
- [ ] Run the focused recorder tests and confirm the new assertions fail for the expected behavior.
- [ ] Implement bounded retry for known rolled-back BUSY/LOCKED errors; do not retry commit-unknown errors.
- [ ] On permanent failure, stop accepting new records, retain the failed batch and already accepted queue entries, and report known-uncommitted versus outcome-unknown counts.
- [ ] Run `go test -count=1 ./internal/recorder ./internal/service` in CGO and pure-Go modes through CI.

### Task 2: Protect active and historical database volumes from pruning

**Files:**
- Create: `internal/recorder/lease_unix.go`
- Create: `internal/recorder/lease_windows.go`
- Modify: `internal/recorder/recorder.go`
- Modify: `internal/recorder/rotation.go`
- Modify: `internal/recorder/history.go`
- Test: `internal/recorder/lease_test.go`

**Interfaces:**
- `acquireFileLease(path string, exclusive, nonblocking bool) (*fileLease, error)`.
- `fileLease.Close() error`.
- Shared leases protect active and application-managed read-only use; pruning requires a non-blocking exclusive lease on the same sidecar.

- [ ] Add failing tests `TestPruneSkipsLeasedArchive` and `TestPruneDeletesArchiveAfterLeaseReleased`.
- [ ] Verify the tests fail against the current unconditional `os.Remove` pruning.
- [ ] Implement Unix flock and Windows LockFileEx sidecar leases.
- [ ] Acquire shared leases for active DB lifetimes and all application-managed read-only access; release only after closing the DB handle.
- [ ] Require an exclusive lease before removing a database and its WAL/SHM files; leave the lease sidecar in place to avoid an unlock/delete race.
- [ ] Run recorder, service, Windows and Linux tests, including race detection.

### Task 3: Unify SQLite driver across CGO and pure-Go builds

**Files:**
- Delete: `internal/recorder/driver_cgo.go`
- Modify: `internal/recorder/driver_purego.go`
- Modify: `go.mod`
- Modify: `go.sum`

- [ ] Add a driver identity regression assertion that expects `driverName == "sqlite"`.
- [ ] Confirm the assertion fails on the current CGO build.
- [ ] Remove the build constraint from the modernc driver file so it is used for both CGO states; remove the mattn SQLite dependency and CGO driver file.
- [ ] Run full Windows and Linux CI, Linux race tests, Linux CGO-disabled tests, and package builds.
- [ ] Verify no source or build script still imports or selects `mattn/go-sqlite3`.

### Final gate

- [ ] Compare the completed branch against `main`; confirm no commits are missing from `main` and no unrelated UI regressions are introduced.
- [ ] Inspect all CI jobs and require success for the latest head commit.
- [ ] Create a pull request to `main`; merge only after all checks are green.
