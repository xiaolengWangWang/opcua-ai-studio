# SQLite P1 Reliability Fixes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox syntax for tracking.

**Goal:** Correct the three P1 SQLite reliability findings without changing existing database contents or regressing the desktop/Web GUI.

**Architecture:** Keep the existing SQLite schema and file layout. Make asynchronous write failures explicit and retain uncommitted accepted records in memory; coordinate retention with OS-backed shared/exclusive leases; use the same modernc.org/sqlite driver in CGO and non-CGO builds.

**Tech Stack:** Go 1.26, database/sql, modernc.org/sqlite v1.60.1, github.com/gofrs/flock v0.12.1, GitHub Actions.

**Spec:** `docs/validation/sqlite-v1.6-implementation-audit.md` and `docs/database/sqlite-unified-design-v1.6.md`.

## Global Constraints

- Preserve existing SQLite tables, rows, legacy read compatibility, and current file naming.
- Do not perform an automatic user-database schema conversion.
- An accepted write is not reported as dropped merely because its transaction failed.
- Do not replay a transaction whose commit outcome is unknown.
- Do not delete an archive while another OPC UA AI Studio process holds the retention lease.
- Keep CGO available for Fyne desktop builds; only unify the SQLite driver.
- Preserve Windows, Linux, Web, CLI, simulator, and current GUI functionality.

## Review Focus

- Disk-full or SQLITE_FULL during a split batch must not duplicate already committed chunks.
- SQLITE_BUSY before commit may retry only after rollback; a commit error must not be replayed.
- Concurrent app instances must not prune each other's active or read-only archive files.
- Process termination must release OS file locks without stale lease ownership.
- External SQLite tools that do not participate in the lease protocol must use snapshots/closed archives for safe retention.

---

### Task 1: Preserve asynchronous write failures

**Files:**
- Modify: `internal/recorder/recorder.go`
- Modify: `internal/recorder/history.go`
- Test: `internal/recorder/reliability_test.go`
- Modify: `internal/recorder/health_test.go`
- Modify: `internal/recorder/storage_test.go` if shared expectations require updates

**Interfaces:**
- Preserve `Health() (int64, error)`.
- Add `Uncommitted() int64` for accepted but not confirmed committed writes.
- Keep failed items in `Recorder.failedBatch`; stop accepting new writes after a terminal writer error.
- Return a close error that includes the uncommitted item count.

- [ ] Add regression test `TestWriteFailureRetainsAcceptedBatch`: drop the packets table after opening, enqueue one packet, close, and assert Close reports one uncommitted item, Dropped remains zero, and the failed batch remains retained.
- [ ] Run the targeted test and confirm it fails on the current implementation.
- [ ] Implement retained failed batches, queue drain on terminal failure, explicit uncommitted accounting, and rejection of subsequent writes.
- [ ] Distinguish commit-outcome-unknown errors; retry only SQLITE_BUSY/SQLITE_LOCKED failures before commit, with at most three attempts and bounded backoff.
- [ ] Run recorder tests and verify existing queue-full/drop behavior remains unchanged.

### Task 2: Protect retention with cross-process leases

**Files:**
- Modify: `internal/recorder/recorder.go`
- Modify: `internal/recorder/rotation.go`
- Modify: `internal/recorder/history.go`
- Modify: `go.mod`
- Test: `internal/recorder/reliability_test.go`

**Interfaces:**
- A recorder holds a shared lease at `.opcua-ai-studio-retention.lock` in its record directory for its lifetime.
- Retention temporarily releases its own shared lease, attempts a non-blocking exclusive lease, and prunes only while exclusive ownership is held.
- If another process owns a shared lease, pruning skips deletion.
- Closing the recorder releases the shared lease after the database is closed.

- [ ] Add regression test `TestPruneSkipsFilesWhileAnotherProcessHoldsLease`: a second shared lease prevents pruning; after release, pruning can proceed.
- [ ] Run the targeted test and confirm it fails on the current implementation.
- [ ] Implement lease acquisition/release and safe exclusive pruning using `github.com/gofrs/flock`.
- [ ] Verify failed startup releases its lease and normal close releases it.
- [ ] Run recorder tests, including daily rotation and multi-window concurrency.

### Task 3: Unify SQLite driver

**Files:**
- Modify: `internal/recorder/driver_purego.go`
- Delete: `internal/recorder/driver_cgo.go`
- Modify: `go.mod`
- Modify: `go.sum` via `go mod tidy` in CI or local verification

**Interfaces:**
- `driverName` is always `sqlite`.
- `writeDSN`, `readDSN`, `isFull`, and `isBusy` use modernc.org/sqlite for all builds.
- CGO remains enabled where required by the Fyne desktop build; it no longer selects a different SQLite driver.

- [ ] Remove the build constraint from the modernc driver file and add the busy/locked classifier.
- [ ] Delete the mattn driver implementation and remove its direct dependency.
- [ ] Run `go mod tidy`, `go vet ./...`, and all recorder tests with CGO enabled and disabled.
- [ ] Verify Windows and Linux CI build/test jobs.

### Task 4: Full verification and integration readiness

**Files:**
- Review all branch changes; update validation report with actual results only.

- [ ] Run `go test -tags "ci no_emoji" -count=1 -timeout 10m ./...` on Windows and Linux CI.
- [ ] Run Linux race tests and pure-Go SQLite/Web integration tests.
- [ ] Run `go vet -tags "ci no_emoji" ./...`.
- [ ] Review the final diff against `main`, then create a PR to `main`.
- [ ] Merge only after required checks are green; verify the resulting `main` commit and CI status.
